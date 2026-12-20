package render

import (
	"encoding/binary"
	"math"

	"github.com/go-gl/mathgl/mgl32"
	"github.com/trogonengine/core/contracts/gfx"
)

// Bound change tracking even when the entire scene moves. Each change
// contributes both the old footprint (erase) and the new one (draw).
const maxShadowChanges = 64

// Remember the previous model before packing overwrites the GPU mirror.
// Batch identity is checked in prepare before trusting the current mesh
// and material for the previous record. An animation may have changed its
// local bounds independently of the model, so keep the full refresh there.
func (r *Renderer) rememberCaster(in *gfx.Instance, old *[instanceStride]byte, oldValid bool) {
	s := &r.shadowCache
	if !s.enabled {
		return
	}
	mat, found := r.material(in.Material)
	if found && (mat.noCast || mat.blend) {
		return
	}
	m, ok := r.meshes.Get(meshHandle(in.Mesh))
	if !oldValid || !found || !ok || m.joints != 0 || m.morphs != nil || len(s.changed) >= 2*maxShadowChanges {
		s.invalidate()
		s.enabled = false
		return
	}
	var previous mgl32.Mat4
	for i := range previous {
		previous[i] = math.Float32frombits(binary.LittleEndian.Uint32(old[4*i:]))
	}
	for _, model := range [...]*mgl32.Mat4{&previous, &in.Transform} {
		box := casterBox(model, m)
		if model[3] != 0 || model[7] != 0 || model[11] != 0 || model[15] != 1 || !finite(box.center[:]...) || !finite(box.half[:]...) {
			s.invalidate()
			s.enabled = false
			return
		}
		s.changed = append(s.changed, box)
	}
}

type shadowBox struct{ center, half mgl32.Vec3 }

// Transform the local box with the absolute linear columns. This covers
// shear and rotation without overestimating a thin object's unscaled axes.
func casterBox(model *mgl32.Mat4, m *mesh) shadowBox {
	box := shadowBox{center: model.Mul4x1(m.center.Vec4(1)).Vec3()}
	for i := range box.half {
		extent := abs32(model[i])*m.half[0] + abs32(model[4+i])*m.half[1] + abs32(model[8+i])*m.half[2]
		// Pad boundary tests for differences in GPU rounding.
		box.half[i] = extent + 1e-5*max(1, extent, abs32(box.center[i]))
	}
	return box
}

func (box *shadowBox) intersects(planes *casterFrustum) bool {
	for i := range planes {
		p := &planes[i]
		n := p.normal
		radius := abs32(n[0])*box.half[0] + abs32(n[1])*box.half[1] + abs32(n[2])*box.half[2]
		if n.Dot(box.center)+p.offset < -radius {
			return false
		}
	}
	return true
}

// Check every resident projection, including those left by earlier views
// that might be reused later. Use the cropped, padded projection for pages.
// CPU draws can bridge short gaps between casters, so test the whole
// shadow frustum even when a sphere lies outside the light's radial range.
func (s *shadowCache) invalidateMoved() {
	if len(s.changed) == 0 {
		return
	}
	for i := range s.layers {
		entry := &s.layers[i]
		if !entry.valid {
			continue
		}
		planes := casterPlanes(entry.vp)
		for _, bound := range s.changed {
			if bound.intersects(&planes) {
				entry.valid = false
				break
			}
		}
	}
}
