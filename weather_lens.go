package render

import (
	"github.com/go-gl/mathgl/mgl32"
	"github.com/trogonengine/core/contracts/gfx"
)

// Each view slot has independent camera history. Temporal AA also supplies
// object velocities when the packet contains tracked parts.
type lensHistory struct {
	frame      uint64
	view, proj mgl32.Mat4
	origin     [3]float64
	size       mgl32.Vec4
	target     gfx.ViewTarget
}

func (h *lensHistory) fill(f *gpuFrame, v *gfx.View, frame uint64) bool {
	l := v.Lens
	f.Grade = mgl32.Vec4{0, min(1, max(-1, l.Contrast)), min(1, max(-1, l.Vibrance))}
	if l.SkinDiffusion {
		f.Grade[3] = 1
	}
	if l.FocusDistance > 0 && l.DefocusPixels > 0 {
		f.Defocus = mgl32.Vec4{l.FocusDistance, min(12, l.DefocusPixels)}
	}
	if l.MotionBlur > 0 || f.Defocus[1] > 0 {
		pairs := l.SamplePairs
		if pairs == 0 {
			pairs = 4
		}
		f.Shutter[3] = float32(min(8, pairs))
	}
	if !(l.MotionBlur > 0) {
		h.frame = 0
		return false
	}
	// A skipped view, resize, target switch, lens change or explicit cut
	// starts a fresh history. A still camera avoids the gather entirely.
	valid := !l.Cut && h.frame != 0 && h.frame+1 == frame && h.size == f.OutputSize &&
		h.target == v.Target && h.proj == v.Proj
	if valid && (h.view != v.View || h.origin != l.Origin) {
		// Subtract absolute origins before converting the displacement to float32.
		d := mgl32.Translate3D(float32(l.Origin[0]-h.origin[0]), float32(l.Origin[1]-h.origin[1]), float32(l.Origin[2]-h.origin[2]))
		relative := h.view.Mul4(d).Mul4(v.View.Inv())
		f.PreviousClip = h.proj.Mul4(relative).Mul4(f.InvProj)
		openShutter(f, l)
	}
	*h = lensHistory{frame, v.View, v.Proj, l.Origin, f.OutputSize, v.Target}
	return valid
}

func openShutter(f *gpuFrame, l gfx.Lens) {
	limit := l.MaxMotionPixels
	if !(limit > 0) {
		limit = 20
	}
	f.Shutter[0], f.Shutter[1], f.Shutter[2] = min(1, l.MotionBlur), min(64, limit), max(0, l.MotionStart)
}

// EDGE_INPUT runs before HUD composition, so its unused prompt binding can
// carry object velocity without changing any non-temporal pipeline layout.
// Cache both alternating atmosphere inputs just as lensPost does.
type motionLens struct {
	group         gfx.BindGroupID
	air, exposure gfx.TextureID
}

func (r *Renderer) motionLensGroup(t *viewTargets, lens bool) (gfx.BindGroupID, error) {
	return r.layerLensGroup(t, lens, t.hdr, t.taa.velocity, &t.taa.blur)
}

func (r *Renderer) layerLensGroup(t *viewTargets, lens bool, hdr, velocity gfx.TextureID, groups *[2]motionLens) (gfx.BindGroupID, error) {
	b := r.postBindings(t, velocity)
	b.Hdr = hdr
	cache := &groups[0]
	if t.volume.pipe != 0 {
		b.AirBuffer = t.volume.air
		if h := t.volume.filter; h != nil && h.pipe != 0 {
			cache = &groups[h.write]
			b.AirBuffer = h.frames[h.write].color
		}
	}
	if lens && t.lens.exposure != 0 {
		b.AutoExposure = t.lens.exposure
	}
	if cache.group == 0 || cache.air != b.AirBuffer || cache.exposure != b.AutoExposure {
		g, err := r.dev.CreateBindGroup(&gfx.BindGroupDesc{Label: "motion.lens", Layout: r.lay.postPass, Entries: b.entries()})
		if err != nil {
			return 0, err
		}
		r.Defer(cache.group.Resource())
		*cache = motionLens{g, b.AirBuffer, b.AutoExposure}
	}
	return cache.group, nil
}
