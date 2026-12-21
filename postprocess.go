package render

import (
	"cmp"
	"fmt"
	"math"
	"slices"

	"github.com/go-gl/mathgl/mgl32"
)

// PostProcess is a complete camera look. All zeroes leave the scene
// unchanged. The HUD and other overlays are composed after these effects.
type PostProcess struct {
	// ExposureEV adds stops to scene, player and automatic exposure [-8,8].
	ExposureEV float32
	// Warmth shifts blue to amber and Tint shifts green to magenta [-1,1].
	Warmth, Tint float32
	// Saturation and Contrast are relative changes [-1,1]. Saturation -1
	// gives monochrome. Contrast pivots at half display-linear intensity.
	Saturation, Contrast float32
	// Per-channel gain offsets [-1,1] for dark, middle and bright tones.
	Shadows, Midtones, Highlights mgl32.Vec3
	// Sharpen controls bounded edge enhancement [0,1].
	Sharpen float32
	// Aberration is the maximum displacement of red and blue in opposite
	// directions at the corners, in output pixels [0,12].
	Aberration float32
}

// PostProcessVolume blends a look into a world-space region. Specify
// either three positive box HalfExtents or a positive sphere Radius.
// Weight is the influence inside the volume, from zero to one. Outside,
// influence falls smoothly to zero over BlendRadius world units.
type PostProcessVolume struct {
	Center, HalfExtents         mgl32.Vec3
	Radius, BlendRadius, Weight float32
	Priority                    int
	Look                        PostProcess
}

type postSettings struct {
	base    PostProcess
	volumes []PostProcessVolume
}

func (p PostProcess) valid() bool {
	if !(p.ExposureEV >= -8 && p.ExposureEV <= 8 && p.Sharpen >= 0 && p.Sharpen <= 1 && p.Aberration >= 0 && p.Aberration <= 12) {
		return false
	}
	for _, v := range [...]float32{p.Warmth, p.Tint, p.Saturation, p.Contrast,
		p.Shadows[0], p.Shadows[1], p.Shadows[2], p.Midtones[0], p.Midtones[1], p.Midtones[2],
		p.Highlights[0], p.Highlights[1], p.Highlights[2]} {
		if !(v >= -1 && v <= 1) {
			return false
		}
	}
	return true
}

// SetPostProcess replaces the base look and all local volumes between
// frames. Volumes are copied. Higher priority blends last, with input
// order deciding ties. A rejected edit leaves all previous settings intact.
func (r *Renderer) SetPostProcess(base PostProcess, volumes ...PostProcessVolume) error {
	if err := r.optionAllowed("post processing"); err != nil {
		return err
	}
	if err := validateLooks(base, volumes); err != nil {
		return err
	}
	list := slices.Clone(volumes)
	slices.SortStableFunc(list, func(a, b PostProcessVolume) int { return cmp.Compare(a.Priority, b.Priority) })
	if base != r.post.base || !slices.Equal(list, r.post.volumes) {
		r.post = postSettings{base, list}
		r.invalidate()
	}
	return nil
}

func (v *PostProcessVolume) influence(eye mgl32.Vec3) float32 {
	d := eye.Sub(v.Center)
	if v.Radius == 0 {
		for i, x := range d {
			d[i] = max(0, max(x, -x)-v.HalfExtents[i])
		}
	}
	outside := d.Len() - v.Radius
	if outside <= 0 {
		return v.Weight
	}
	if outside >= v.BlendRadius {
		return 0
	}
	t := 1 - outside/v.BlendRadius
	return v.Weight * t * t * (3 - 2*t)
}

// PostProcessAt resolves the look for a camera at eye. Each view samples
// independently once per frame, including when views share the same scene.
func (r *Renderer) PostProcessAt(eye mgl32.Vec3) PostProcess {
	p := r.post.base
	if !finite(eye[:]...) {
		return p
	}
	for i := range r.post.volumes {
		v := &r.post.volumes[i]
		t := v.influence(eye)
		if t == 0 {
			continue
		}
		b := v.Look
		if t == 1 {
			p = b
			continue
		}
		mix := func(a, b float32) float32 { return a + (b-a)*t }
		vec := func(a, b mgl32.Vec3) mgl32.Vec3 { return a.Add(b.Sub(a).Mul(t)) }
		p = PostProcess{
			ExposureEV: mix(p.ExposureEV, b.ExposureEV), Warmth: mix(p.Warmth, b.Warmth), Tint: mix(p.Tint, b.Tint),
			Saturation: mix(p.Saturation, b.Saturation), Contrast: mix(p.Contrast, b.Contrast),
			Shadows: vec(p.Shadows, b.Shadows), Midtones: vec(p.Midtones, b.Midtones), Highlights: vec(p.Highlights, b.Highlights),
			Sharpen: mix(p.Sharpen, b.Sharpen), Aberration: mix(p.Aberration, b.Aberration),
		}
	}
	return p
}

func (r *Renderer) fillPostProcess() {
	f := &r.frame
	p := r.PostProcessAt(f.CameraPos.Vec3())
	if p.ExposureEV != 0 {
		f.Env[1] *= float32(math.Exp2(float64(p.ExposureEV)))
		p.ExposureEV = 0
	}
	if p == (PostProcess{}) {
		return
	}
	// Red gain is always positive for a configured look. Zero in an
	// untouched frame lets the standard lens pass skip the entire filter.
	f.Balance = mgl32.Vec4{1 + .35*p.Warmth + .15*p.Tint, 1 - .3*p.Tint, 1 - .35*p.Warmth + .15*p.Tint, p.Aberration}
	f.DarkGrade = p.Shadows.Vec4(p.Contrast)
	f.MidGrade = p.Midtones.Vec4(p.Saturation)
	f.BrightGrade = p.Highlights.Vec4(p.Sharpen)
}

func validateLooks(base PostProcess, volumes []PostProcessVolume) error {
	if !base.valid() {
		return fmt.Errorf("render: invalid base post-process settings")
	}
	for i, v := range volumes {
		h := v.HalfExtents
		sphere := v.Radius > 0 && h == (mgl32.Vec3{})
		box := v.Radius == 0 && h[0] > 0 && h[1] > 0 && h[2] > 0
		if !finite(v.Center[0], v.Center[1], v.Center[2], h[0], h[1], h[2], v.Radius, v.BlendRadius, v.Weight) ||
			!(sphere || box) || v.BlendRadius < 0 || v.Weight < 0 || v.Weight > 1 || !v.Look.valid() {
			return fmt.Errorf("render: invalid post-process volume %d", i)
		}
	}
	return nil
}

// PostProcessSettings returns an independent snapshot in priority order.
func (r *Renderer) PostProcessSettings() (PostProcess, []PostProcessVolume) {
	return r.post.base, slices.Clone(r.post.volumes)
}
