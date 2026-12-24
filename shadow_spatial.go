package render

import (
	"encoding/binary"
	"math"

	"github.com/go-gl/mathgl/mgl32"
	"github.com/trogonengine/core/contracts/gfx"
)

// Flush bounded chunks rather than discarding all projections when a
// crowd moves. Each change contributes an old and a new box.
const shadowChangeBatch = 64

type casterMotion struct {
	slot      uint32
	fixedRoot bool
}

// Wind-driven canopy rotations keep the pivot fixed. A rebase, translation,
// fade or coverage change must invalidate both footprints immediately.
func fixedWindRoot(in *gfx.Instance, old *[instanceStride]byte) bool {
	equal := func(offset int, v float32) bool {
		return binary.LittleEndian.Uint32(old[offset:]) == math.Float32bits(v)
	}
	return equal(48, in.Transform[12]) && equal(52, in.Transform[13]) && equal(56, in.Transform[14]) && equal(76, in.Color[3]) && equal(92, in.Fade) &&
		old[channelByte] == unshared(in.Channels)
}

// Remember the previous model before packing overwrites the GPU mirror.
// Batch identity is checked in prepare before trusting the current mesh
// and material for the previous record. Deforming meshes use the saved
// pose box instead, since their bind geometry may be far from the shadow.
func (r *Renderer) rememberCaster(slot uint32, in *gfx.Instance, old *[instanceStride]byte, oldValid bool) {
	s := &r.shadowCache
	if !s.enabled {
		return
	}
	mat, found := r.material(in.Material)
	if found && mat.noCast {
		return
	}
	m, ok := r.meshes.Get(meshHandle(in.Mesh))
	if !oldValid || !found || !ok {
		s.invalidate()
		s.enabled = false
		return
	}
	if m.joints != 0 || m.morphs != nil || m.dynamic || mat.margin > 0 || mat.texturedShadow() {
		s.moved = append(s.moved, casterMotion{slot, mat.margin > 0 && s.windPeriod > 1 && fixedWindRoot(in, old)})
		return
	}
	if s.exhausted {
		return
	}
	var previous mgl32.Mat4
	for i := range previous {
		previous[i] = math.Float32frombits(binary.LittleEndian.Uint32(old[4*i:]))
	}
	model := &in.Transform
	if !affineShadow(&previous) || !affineShadow(model) {
		s.invalidate()
		s.enabled = false
		return
	}
	current := casterBox(model, m)
	var before shadowBox
	if [12]float32(previous[:12]) == [12]float32(model[:12]) {
		// Most moving props translate without changing their extents.
		before = current
		before.center = shadowCenter(&previous, m.center)
		for i := range 3 {
			before.half[i] += 1e-5 * abs32(before.center[i])
		}
	} else {
		before = casterBox(&previous, m)
	}
	if !current.valid() || !before.valid() {
		s.invalidate()
		s.enabled = false
		return
	}
	s.addChange(before)
	s.addChange(current)
}

type shadowBox struct{ center, half mgl32.Vec3 }

func affineShadow(m *mgl32.Mat4) bool {
	return m[3] == 0 && m[7] == 0 && m[11] == 0 && m[15] == 1
}

func (b shadowBox) valid() bool {
	return finite(b.center[:]...) && finite(b.half[:]...)
}

func (s *shadowCache) addChange(b shadowBox) {
	if s.deferPages && len(s.changed) == maxPageBoxes {
		s.deferPages = false
		s.invalidateMoved()
	}
	s.changed = append(s.changed, b)
	if !s.deferPages && len(s.changed) == 2*shadowChangeBatch {
		s.invalidateMoved()
	}
}

// Transform the local box with the absolute linear columns. This covers
// shear and rotation without overestimating a thin object's unscaled axes.
func casterBox(model *mgl32.Mat4, m *mesh) shadowBox {
	return transformShadowBox(model, m.center, m.half)
}

func shadowCenter(m *mgl32.Mat4, c mgl32.Vec3) mgl32.Vec3 {
	return mgl32.Vec3{
		m[0]*c[0] + m[4]*c[1] + m[8]*c[2] + m[12],
		m[1]*c[0] + m[5]*c[1] + m[9]*c[2] + m[13],
		m[2]*c[0] + m[6]*c[1] + m[10]*c[2] + m[14],
	}
}

func transformShadowBox(m *mgl32.Mat4, center, half mgl32.Vec3) shadowBox {
	b := shadowBox{center: shadowCenter(m, center)}
	for i := range 3 {
		extent := abs32(m[i])*half[0] + abs32(m[i+4])*half[1] + abs32(m[i+8])*half[2]
		// Pad boundary tests for differences in GPU rounding.
		b.half[i] = extent + 1e-5*(1+extent+abs32(b.center[i]))
	}
	return b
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
	s.testChanged(s.layers[:], s.changed, false)
	s.changed = s.changed[:0]
}

// Retain deferred dirtiness when the wind stops or the page goes offscreen.
// A physical layer replacement clears its old deadline.
func (s *shadowCache) beginWind(r *Renderer) {
	s.windBoxes = s.windBoxes[:0]
	s.frame = r.stats.Frames + 1
	s.localBase = r.cascades()
	s.windPeriod = uint64(min(r.cfg.WindShadowFrames, 4))
	for i := range s.layers {
		e := &s.layers[i]
		if e.windDue != 0 && (s.frame >= e.windDue || s.windPeriod <= 1) {
			e.valid = false
			e.windDue = 0
		}
	}
}

func (s *shadowCache) testChanged(layers []shadowLayer, boxes []shadowBox, wind bool) {
	// Reject a distant group in one test per projection.
	var group shadowBox
	if len(boxes) > 8 {
		group = enclosingShadowBox(boxes)
	}
	s.exhausted = true
	for i := range layers {
		entry := &layers[i]
		if !entry.valid {
			continue
		}
		planes := casterPlanes(entry.vp)
		if len(boxes) > 8 && !group.intersects(&planes) {
			s.exhausted = false
			continue
		}
		for _, bound := range boxes {
			if bound.intersects(&planes) {
				if wind && i >= s.localBase && i < sunPageStart {
					// All faces of a light share a phase, including page seams.
					key := math.Float32bits(entry.reach[0])*31 + math.Float32bits(entry.reach[1])*17 + math.Float32bits(entry.reach[2])
					key ^= key >> 16
					key ^= key >> 8
					delay := (uint64(key) + s.windPeriod - s.frame%s.windPeriod) % s.windPeriod
					if delay > 0 {
						entry.windDue = s.frame + delay
						break
					}
				}
				entry.valid = false
				break
			}
		}
		if entry.valid {
			s.exhausted = false
		}
	}
}

func enclosingShadowBox(boxes []shadowBox) shadowBox {
	lo, hi := boxes[0].center.Sub(boxes[0].half), boxes[0].center.Add(boxes[0].half)
	for _, b := range boxes[1:] {
		for i := range lo {
			lo[i] = min(lo[i], b.center[i]-b.half[i])
			hi[i] = max(hi[i], b.center[i]+b.half[i])
		}
	}
	return shadowBox{center: lo.Add(hi).Mul(.5), half: hi.Sub(lo).Mul(.5)}
}
