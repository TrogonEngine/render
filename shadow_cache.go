package render

import (
	"bytes"
	"slices"
	"strings"

	"github.com/go-gl/mathgl/mgl32"
	"github.com/trogonengine/core/contracts/gfx"
)

// ShadowCacheStats counts camera shadow maps in the latest frame. Probe
// captures and GPU-conditional pages are excluded from both counts.
// See [GPUShadowStats.ConditionalPages] for the latter.
type ShadowCacheStats struct {
	Rendered, Reused int
}

// ShadowCacheStats reports maps (or pages) redrawn and reused in the last frame.
func (r *Renderer) ShadowCacheStats() ShadowCacheStats { return r.shadowCache.stats }

type shadowLayer struct {
	vp      mgl32.Mat4
	reach   mgl32.Vec4
	uniform gfx.BufferID // last view buffer written for this projection
	valid   bool
	windDue uint64
	skip    uint8 // viewTargets.shadowSkip
}

// holds reports whether the layer still has the shadows a view needs there.
func (e *shadowLayer) holds(t *viewTargets, layer int) bool {
	return e.valid && e.vp == t.shadowVP[layer] && e.reach == t.shadowReach[layer] && e.skip == t.shadowSkip[layer]
}

// One record per physical map or page. The last view to write it
// owns it. Queue ordering lets a later frame read it without waiting.
type shadowCache struct {
	layers                [maxShadowProjections]shadowLayer
	deferPages            bool // stage changed bounds until the shadow pass
	exhausted             bool // all previously cached projections have been invalidated
	windBoxes             []shadowBox
	windPeriod, frame     uint64
	localBase             int
	changed               []shadowBox
	moved                 []casterMotion // changed animated slots in GPU order
	poses                 []shadowBox    // previous world boxes in depth batch order
	batches               []batch
	joints                []byte // owned copy of matrices used by skinned casters
	stats                 ShadowCacheStats
	enabled, customShader bool
	mutable               bool
	wind                  gfx.Wind
}

func (s *shadowCache) invalidate() {
	for i := range s.layers {
		s.layers[i].valid = false
	}
}

func (s *shadowCache) reloaded(name string) {
	// A replacement vertex program may depend on arbitrary frame data.
	if name == shadowShader || name == shadowMask || strings.HasPrefix(name, shadowShader+".") || strings.HasPrefix(name, shadowMask+".") {
		s.customShader = true
		s.enabled = false
		s.invalidate()
	}
}

// Toggling all weights to zero changes the program, but packed slot
// comparisons already record that transition. A split, join or reorder
// still needs a fresh snapshot.
func sameShadowBatches(a, b []batch) bool {
	return slices.EqualFunc(a, b, func(x, y batch) bool {
		// Dispatch slots are assigned after preparing shadow geometry.
		// Switching to or from GPU level selection can change the
		// range even though the batch's placeholder level is zero.
		if (x.cameraSlot^y.cameraSlot)&cameraLODFlag != 0 {
			return false
		}
		x.cameraSlot, x.casterSlot = y.cameraSlot, y.casterSlot
		x.morphed = y.morphed
		return x == y
	})
}

// A change in camera distance can split one mesh into several LOD runs.
// Compare the overlapping ranges in packed-slot space. rememberCaster
// already covers transforms moved by the sort, provided slot identity
// (including the mesh) is unchanged. Cover stationary switches here too.
func (s *shadowCache) updateLevels(r *Renderer, p *gfx.FramePacket) bool {
	old, next := s.batches, r.depthBatches
	if len(old) == 0 || len(next) == 0 {
		return false
	}
	a, b := old[0], next[0]
	for {
		count := min(a.count, b.count)
		x, y := a, b
		x.lod, x.count, y.count = y.lod, count, count
		if count == 0 || x != y {
			return false
		}
		if a.lod != b.lod {
			mat, m, ok := r.batchObjects(b)
			if !ok || !mat.rigid || m.dynamic || m.joints != 0 || m.morphs != nil || b.cameraSlot&cameraLODFlag != 0 {
				return false
			}
			for _, i := range r.order[b.first : b.first+count] {
				model := &p.Instances[i].Transform
				box := casterBox(model, m)
				for k := range box.half {
					box.half[k] += mat.margin
				}
				if !affineShadow(model) || !box.valid() {
					return false
				}
				s.addChange(box)
			}
		}
		a.first, a.count = a.first+count, a.count-count
		b.first, b.count = b.first+count, b.count-count
		if a.count == 0 {
			old = old[1:]
			if len(old) == 0 {
				return b.count == 0 && len(next) == 1
			}
			a = old[0]
		}
		if b.count == 0 {
			next = next[1:]
			if len(next) == 0 {
				return false
			}
			b = next[0]
		}
	}
}

func (s *shadowCache) prepare(r *Renderer, p *gfx.FramePacket) {
	changedLayout := !sameShadowBatches(s.batches, r.depthBatches)
	refresh := !s.enabled || changedLayout && !s.updateLevels(r, p)
	s.enabled = false
	if r.cfg.NoShadowCache || s.customShader || !r.hasShadowLights(p) {
		s.invalidate()
		return
	}
	// Batch identity covers LOD changes and mesh/material replacement
	// even when none of the packed instance bytes changed.
	if refresh {
		s.invalidate()
		s.poses = s.poses[:0]
	}
	if refresh || changedLayout {
		s.batches = append(s.batches[:0], r.depthBatches...)
	}
	current := uploadBytes(p.Joints[:min(len(p.Joints), gfx.MaxFrameJoints)])
	// During compute playback the packet supplies only the palette layout.
	// Invalidate moving tracks by their clip-wide bounds, without reading
	// the matrices back or decoding the placeholder packet joints.
	playback := r.animation.gpu
	jointsChanged := !playback && !bytes.Equal(s.joints, current)
	playing := playback && r.animation.changed
	windChanged := s.wind != p.Environment.Wind
	s.wind = p.Environment.Wind
	s.mutable = false
	pose := 0
	moved := s.moved
	for _, b := range r.depthBatches {
		mat, m, ok := r.batchObjects(b)
		if !ok {
			s.invalidate()
			return
		}
		if mat.noCast {
			continue
		}
		// Unbounded vertex programs still require a full refresh. Paged
		// shadows keep both footprints for all bounded moving casters.
		mutable := m.dynamic || mat.texturedShadow() || mat.margin > 0
		if mutable && ((!r.cfg.VirtualSunShadows && !r.cfg.VirtualShadows) || m.dynamic && !m.streamed() || !mat.rigid) {
			s.invalidate()
			return
		}
		s.mutable = s.mutable || mutable
		if !mutable && m.joints == 0 && m.morphs == nil {
			continue
		}
		// Alpha coverage may be edited in place. Dynamic streams and
		// masks only touch projections intersecting the affected object.
		dirty := mat.texturedShadow() || m.dynamic || mat.margin > 0 && windChanged
		pushed := mat.wind.Push > 0 && r.grass.moved
		if !refresh && !dirty && !pushed && len(moved) == 0 && !jointsChanged && !playing && r.morphs.uploads.count == 0 {
			pose += int(b.count)
			continue
		}
		for j, i := range r.order[b.first : b.first+b.count] {
			slot := b.first + uint32(j)
			for len(moved) > 0 && moved[0].slot < slot {
				moved = moved[1:]
			}
			modified := len(moved) > 0 && moved[0].slot == slot
			sway := modified && moved[0].fixedRoot && windChanged
			changed := refresh || dirty || modified
			in := &p.Instances[i]
			changed = changed || pushed && r.grass.touches(&in.Transform, m)
			var joints []mgl32.Mat4
			if m.joints != 0 && playback {
				changed = changed || playing && r.animation.changedPalette(p, in.Palette)
			} else if m.joints != 0 {
				first := p.Palettes[in.Palette-1].First
				joints = p.Joints[first : first+m.joints]
				if !changed && jointsChanged {
					start, end := int(first)*jointStride, int(first+m.joints)*jointStride
					changed = end > len(s.joints) || !bytes.Equal(s.joints[start:end], current[start:end])
				}
			}
			var shape morphed
			if b.morphed {
				shape = r.morphs.shape(i)
			}
			if changed || shape.changed {
				var box shadowBox
				var valid bool
				if playback && m.joints != 0 || s.exhausted && !refresh {
					// The clip envelope covers GPU playback. This same conservative
					// footprint suffices when all maps already need a redraw.
					box, valid = crowdShadowBox(&in.Transform, joints, r.spheres[i])
				} else {
					box, valid = poseShadowBox(&in.Transform, m, shape.grow, joints)
					for k := range box.half {
						box.half[k] += mat.margin
					}
					valid = valid && box.valid()
				}
				if !valid {
					s.invalidate()
					return
				}
				if refresh {
					s.poses = append(s.poses, box)
				} else {
					if !s.exhausted {
						if s.windPeriod > 1 && mat.margin > 0 && (!modified || sway) && !m.dynamic && m.joints == 0 && m.morphs == nil {
							// Cover the pivot's previous orientation too.
							if sway {
								s.windBoxes = append(s.windBoxes, s.poses[pose])
							}
							s.windBoxes = append(s.windBoxes, box)
						} else {
							s.addChange(s.poses[pose])
							s.addChange(box)
						}
					}
					s.poses[pose] = box
				}
			}
			pose++
		}
	}
	// Do not overwrite a changed joint until every caster using that
	// palette (including nonadjacent or overlapping ranges) has seen it.
	if jointsChanged {
		s.joints = append(s.joints[:0], current...)
	}
	if len(s.windBoxes) > 0 {
		s.testChanged(s.layers[:], s.windBoxes, true)
	}
	if !s.deferPages || len(s.changed) == 0 {
		s.deferPages = false
		s.invalidateMoved()
	}
	s.enabled = true
}

// Morph displacement occurs before skinning. Nonnegative normalized
// influences keep a blended vertex inside the union's enclosing box.
func poseShadowBox(model *mgl32.Mat4, m *mesh, grow float32, joints []mgl32.Mat4) (shadowBox, bool) {
	if !affineShadow(model) {
		return shadowBox{}, false
	}
	half := m.half.Add(mgl32.Vec3{grow, grow, grow})
	if len(joints) == 0 {
		b := transformShadowBox(model, m.center, half)
		return b, b.valid()
	}
	var boxes [gfx.MaxPaletteJoints]shadowBox
	for j := range joints {
		if !affineShadow(&joints[j]) {
			return shadowBox{}, false
		}
		world := model.Mul4(joints[j])
		boxes[j] = transformShadowBox(&world, m.center, half)
		if !boxes[j].valid() {
			return shadowBox{}, false
		}
	}
	box := enclosingShadowBox(boxes[:len(joints)])
	return box, box.valid()
}

// Instance culling uses the longest matrix column for scale. The Frobenius
// norm is at most sqrt(3) times that length. Two affine transforms (joint
// then model) therefore need at most a factor of three, including shear.
func crowdShadowBox(model *mgl32.Mat4, joints []mgl32.Mat4, sphere mgl32.Vec4) (shadowBox, bool) {
	if !affineShadow(model) {
		return shadowBox{}, false
	}
	for i := range joints {
		if !affineShadow(&joints[i]) {
			return shadowBox{}, false
		}
	}
	radius := 3 * sphere[3]
	b := shadowBox{center: sphere.Vec3(), half: mgl32.Vec3{radius, radius, radius}}
	return b, b.valid()
}
