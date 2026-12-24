package render

import (
	"cmp"
	"fmt"
	"math"
	"slices"

	"github.com/go-gl/mathgl/mgl32"

	"github.com/trogonengine/core/contracts/gfx"
)

// PostProcess is a complete camera look: see [gfx.PostProcess].
type PostProcess = gfx.PostProcess

// PostProcessVolume blends a look into a region: see [gfx.PostProcessVolume].
type PostProcessVolume = gfx.PostProcessVolume

type postSettings struct {
	base    PostProcess
	volumes []PostProcessVolume
	packet  []PostProcessVolume // of the frame's packet, by priority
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
	slices.SortStableFunc(list, byPriority)
	if base != r.post.base || !slices.Equal(list, r.post.volumes) {
		r.post.base, r.post.volumes = base, list
		r.invalidate()
	}
	return nil
}

// PostProcessAt resolves the look for a camera at eye. Each view samples
// independently once per frame, including when views share the same scene.
// The volumes of a packet blend in as it is drawn and are not part of it.
func (r *Renderer) PostProcessAt(eye mgl32.Vec3) PostProcess {
	return r.lookAt(eye, nil)
}

// lookAt also blends extra, by priority after the renderer's own volumes.
func (r *Renderer) lookAt(eye mgl32.Vec3, extra []PostProcessVolume) PostProcess {
	p := r.post.base
	if !finite(eye[:]...) {
		return p
	}
	own := r.post.volumes
	for len(own)+len(extra) > 0 {
		list := &own
		if len(own) == 0 || len(extra) > 0 && extra[0].Priority < own[0].Priority {
			list = &extra
		}
		v := &(*list)[0]
		*list = (*list)[1:]
		if t := v.Influence(eye); t > 0 {
			p = p.Mix(v.Look, t)
		}
	}
	return p
}

func byPriority(a, b PostProcessVolume) int { return cmp.Compare(a.Priority, b.Priority) }

// beginPost orders the packet's volumes.
func (r *Renderer) beginPost(p *gfx.FramePacket) error {
	r.post.packet = append(r.post.packet[:0], p.PostVolumes...)
	for i := range r.post.packet {
		if !r.post.packet[i].Valid() {
			return fmt.Errorf("render: invalid packet post-process volume %d", i)
		}
	}
	slices.SortStableFunc(r.post.packet, byPriority)
	return nil
}

func (r *Renderer) fillPostProcess() {
	f := &r.frame
	p := r.lookAt(f.CameraPos.Vec3(), r.post.packet)
	if p.ExposureEV != 0 {
		f.Env[1] *= float32(math.Exp2(float64(p.ExposureEV)))
	}
	r.look.now = p.Settled()
	grade := PostProcess{Warmth: p.Warmth, Tint: p.Tint, Saturation: p.Saturation, Contrast: p.Contrast,
		Shadows: p.Shadows, Midtones: p.Midtones, Highlights: p.Highlights, Sharpen: p.Sharpen, Aberration: p.Aberration}
	if grade == (PostProcess{}) {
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
	if !base.Valid() {
		return fmt.Errorf("render: invalid base post-process settings")
	}
	for i := range volumes {
		if !volumes[i].Valid() {
			return fmt.Errorf("render: invalid post-process volume %d", i)
		}
	}
	return nil
}

// PostProcessSettings returns an independent snapshot in priority order.
func (r *Renderer) PostProcessSettings() (PostProcess, []PostProcessVolume) {
	return r.post.base, slices.Clone(r.post.volumes)
}
