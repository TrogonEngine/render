package render

import (
	"github.com/go-gl/mathgl/mgl32"
	"github.com/trogonengine/core/contracts/gfx"
)

// Keep the previous camera only. No colour history, per-instance tracking
// or motion texture is needed. Each view slot has independent history.
type lensHistory struct {
	frame      uint64
	view, proj mgl32.Mat4
	origin     [3]float64
	size       mgl32.Vec4
	target     gfx.ViewTarget
}

func (h *lensHistory) fill(f *gpuFrame, v *gfx.View, frame uint64) {
	l := v.Lens
	f.Grade = mgl32.Vec4{min(1, max(0, l.Vignette)), min(1, max(-1, l.Contrast)), min(1, max(-1, l.Vibrance))}
	if l.FocusDistance > 0 && l.DefocusPixels > 0 {
		f.Focus = mgl32.Vec4{l.FocusDistance, min(12, l.DefocusPixels)}
	}
	if l.MotionBlur > 0 || f.Focus[1] > 0 {
		pairs := l.SamplePairs
		if pairs == 0 {
			pairs = 4
		}
		f.Shutter[3] = float32(min(8, pairs))
	}
	if !(l.MotionBlur > 0) {
		h.frame = 0
		return
	}
	// A skipped view, resize, target switch, lens change or explicit cut
	// starts a fresh history. A still camera avoids the gather entirely.
	if !l.Cut && h.frame != 0 && h.frame+1 == frame && h.size == f.OutputSize &&
		h.target == v.Target && h.proj == v.Proj && (h.view != v.View || h.origin != l.Origin) {
		// Subtract absolute origins before converting the displacement to float32.
		d := mgl32.Translate3D(float32(l.Origin[0]-h.origin[0]), float32(l.Origin[1]-h.origin[1]), float32(l.Origin[2]-h.origin[2]))
		relative := h.view.Mul4(d).Mul4(v.View.Inv())
		f.PreviousClip = h.proj.Mul4(relative).Mul4(f.InvProj)
		limit := l.MaxMotionPixels
		if !(limit > 0) {
			limit = 20
		}
		f.Shutter[0], f.Shutter[1], f.Shutter[2] = min(1, l.MotionBlur), min(64, limit), max(0, l.MotionStart)
	}
	*h = lensHistory{frame, v.View, v.Proj, l.Origin, f.OutputSize, v.Target}
}
