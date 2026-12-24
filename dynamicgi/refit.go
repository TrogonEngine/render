package dynamicgi

import (
	"fmt"
	"slices"

	"github.com/trogonengine/core/contracts/gfx"
)

// BVH construction permutes triangles. Map an instance's original triangle
// range back to its current storage slots and the leaves enclosing them.
type slot struct{ tri, leaf int }

// Compare only animation data consumed by this instance.
func (s *Scene) sameWeights(p *gfx.FramePacket, item *part) bool {
	if r := item.Morphs; r.Count != 0 {
		end := uint64(r.First) + uint64(r.Count)
		if end > uint64(len(p.Morphs)) || end > uint64(len(s.morphs)) ||
			!slices.Equal(s.morphs[r.First:end], p.Morphs[r.First:end]) {
			return false
		}
	}
	return true
}

func (s *Scene) samePose(p *gfx.FramePacket, item *part) bool {
	return s.sameWeights(p, item) && s.samePalette(p, item)
}

func (s *Scene) samePalette(p *gfx.FramePacket, item *part) bool {
	if len(item.mesh.Skin) == 0 {
		return true
	}
	i := item.Palette - 1
	if uint64(i) >= uint64(len(p.Palettes)) || uint64(i) >= uint64(len(s.palettes)) {
		return false
	}
	pal := p.Palettes[i]
	end := uint64(pal.First) + uint64(pal.Count)
	if pal != s.palettes[i] || end > uint64(len(p.Joints)) {
		return false
	}
	return s.skinned || end <= uint64(len(s.joints)) && slices.Equal(p.Joints[pal.First:end], s.joints[pal.First:end])
}

// Stage every replacement before mutating the live tree. A changed number
// of visible, nondegenerate triangles invalidates the instance ranges.
func (s *Scene) updateGeometry(p *gfx.FramePacket, skin, windChanged bool) (bool, error) {
	if len(s.parts) != len(s.staging) || skin != s.skinned {
		return s.rebuild(p, skin)
	}
	s.scratch = s.scratch[:0]
	modelsChanged, weightsChanged, streamChanged, jointsChanged := false, false, false, false
	for i := range s.staging {
		item := &s.staging[i]
		prev := s.parts[i]
		if skin && (item.deforms() || prev.deforms()) {
			if s.offsets[i+1] == s.offsets[i] {
				if *item != prev || !s.samePose(p, item) {
					return s.rebuild(p, skin)
				}
				continue
			}
			if item.Transform != prev.Transform {
				for _, x := range item.Transform {
					if !finite(x) {
						return false, fmt.Errorf("dynamicgi: instance %d: invalid skin transform", i)
					}
				}
				modelsChanged = true
				prev.Transform = item.Transform
			}
			if item.stream.Revision != prev.stream.Revision {
				streamChanged = true
				prev.stream.Revision = item.stream.Revision
			}
			if err := checkMorphRange(p, item); err != nil {
				return false, fmt.Errorf("dynamicgi: instance %d: %w", i, err)
			}
			if item.Morphs != prev.Morphs || !s.sameWeights(p, item) {
				weightsChanged = true
				prev.Morphs = item.Morphs
			}
			if *item != prev || !s.samePalette(p, item) {
				return s.rebuild(p, skin)
			}
			if s.packetPose && len(item.mesh.Skin) > 0 {
				pal := p.Palettes[item.Palette-1]
				end := pal.First + pal.Count
				if uint64(end) > uint64(len(s.joints)) || !slices.Equal(p.Joints[pal.First:end], s.joints[pal.First:end]) {
					jointsChanged = true
				}
			}
			continue
		}
		if *item == prev && s.samePose(p, item) && (!windChanged || item.bend == (gfx.WindBend{})) {
			continue
		}
		start := len(s.scratch)
		if err := s.appendMesh(p, item, -1); err != nil {
			return false, fmt.Errorf("dynamicgi: instance %d: %w", i, err)
		}
		if len(s.scratch)-start != s.offsets[i+1]-s.offsets[i] {
			return s.rebuild(p, skin)
		}
		for j := start; j < len(s.scratch); j++ {
			s.scratch[j].source = s.offsets[i] + (j - start)
		}
	}
	w := &s.world
	if s.gpu != nil && s.gpu.builder != nil {
		// Staging follows packet order, so changed indices are already sorted.
		// Bounds depend on positions alone, not color or texture changes.
		w.changedTris = w.changedTris[:0]
		for _, t := range s.scratch {
			old := &w.tris[t.source]
			if *old == t {
				continue
			}
			if old.a != t.a || old.e1 != t.e1 || old.e2 != t.e2 {
				s.gpu.builder.moved = true
			}
			*old = t
			w.changedTris = append(w.changedTris, t.source)
		}
		s.gpu.refit(nil, w.changedTris)
		k := &s.gpu.skin
		k.modelsDirty = k.modelsDirty || modelsChanged
		k.windDirty = k.windDirty || windChanged && skin
		k.weightsDirty = k.weightsDirty || weightsChanged
		k.streamDirty = k.streamDirty || streamChanged
		k.jointsDirty = k.jointsDirty || jointsChanged
		return windChanged && skin || modelsChanged || weightsChanged || jointsChanged || streamChanged || len(w.changedTris) > 0, nil
	}
	w.refit(s.scratch)
	if len(w.changedTris) == 0 {
		return false, nil
	}
	// Long-distance motion can leave previously local groups spanning the
	// scene. Bound the growth of aggregate traversal surface area.
	if w.area > 2*w.buildArea {
		w.rebuild()
		if s.gpu != nil {
			s.gpu.dirty = true
		}
	} else if s.gpu != nil {
		s.gpu.refit(w.changedNodes, w.changedTris)
	}
	return true, nil
}

func (s *Scene) rebuild(p *gfx.FramePacket, skin bool) (bool, error) {
	offsets := make([]int, len(s.staging)+1)
	s.skinScratch = s.skinScratch[:0]
	s.runScratch = s.runScratch[:0]
	s.scratch = s.scratch[:0]
	models := 0
	for i := range s.staging {
		model := -1
		if skin && s.staging[i].deforms() {
			model = models
			models++
		}
		if err := s.appendMesh(p, &s.staging[i], model); err != nil {
			return false, fmt.Errorf("dynamicgi: instance %d: %w", i, err)
		}
		offsets[i+1] = len(s.scratch)
	}
	var table morphTable
	if skin {
		if err := table.build(s.staging, s.gpu.dev.Caps().Limits); err != nil {
			return false, err
		}
	}
	s.table = table
	s.runs, s.runScratch = s.runScratch, s.runs
	s.offsets = offsets
	s.skinned, s.skinModels = skin, models
	s.skinRecords, s.skinScratch = s.skinScratch, s.skinRecords
	for i := range s.scratch {
		s.scratch[i].source = i
	}
	s.world.tris, s.scratch = s.scratch, s.world.tris
	if s.gpu == nil || s.gpu.builder == nil {
		s.world.rebuild()
	}
	if s.gpu != nil {
		s.gpu.dirty = true
	}
	return true, nil
}

func (w *world) rebuild() {
	w.nodes = w.nodes[:0]
	w.changedNodes, w.changedTris = w.changedNodes[:0], w.changedTris[:0]
	w.slots = slices.Grow(w.slots[:0], len(w.tris))[:len(w.tris)]
	w.area = 0
	if len(w.tris) > 0 {
		w.build(0, len(w.tris), -1)
	}
	w.buildArea = w.area
}

func (n *node) bounds(tris []triangle) {
	n.lo, n.hi = tris[0].a, tris[0].a
	for _, t := range tris {
		for j := range 3 {
			a := t.a[j]
			n.lo[j] = min(n.lo[j], a, a+t.e1[j], a+t.e2[j])
			n.hi[j] = max(n.hi[j], a, a+t.e1[j], a+t.e2[j])
		}
	}
}

// Half the box surface area. Use float64 for the accumulated differences.
func (n *node) area() float64 {
	x := float64(n.hi[0]) - float64(n.lo[0])
	y := float64(n.hi[1]) - float64(n.lo[1])
	z := float64(n.hi[2]) - float64(n.lo[2])
	return x*y + y*z + x*z
}

func (w *world) refit(changes []triangle) {
	w.changedNodes = w.changedNodes[:0]
	w.changedTris = w.changedTris[:0]
	for _, t := range changes {
		slot := w.slots[t.source]
		old := &w.tris[slot.tri]
		if *old == t {
			continue
		}
		if old.a != t.a || old.e1 != t.e1 || old.e2 != t.e2 {
			for k := slot.leaf; k >= 0 && !w.nodes[k].marked; k = w.nodes[k].parent {
				w.nodes[k].marked = true
				w.changedNodes = append(w.changedNodes, k)
			}
		}
		*old = t
		w.changedTris = append(w.changedTris, slot.tri)
	}
	// Parents precede their children in the stackless layout. Walk backward
	// to update both children before combining their bounds, once per node.
	slices.Sort(w.changedNodes)
	slices.Sort(w.changedTris)
	// Compact changed bounds into the tail as we go. Parents whose
	// bounds stayed fixed do not need to cross the GPU queue.
	first := len(w.changedNodes)
	for i := first - 1; i >= 0; i-- {
		k := w.changedNodes[i]
		n := &w.nodes[k]
		before := n.area()
		lo, hi := n.lo, n.hi
		if n.count != 0 {
			n.bounds(w.tris[n.first : n.first+n.count])
		} else {
			left := &w.nodes[k+1]
			right := &w.nodes[left.escape]
			for j := range 3 {
				n.lo[j] = min(left.lo[j], right.lo[j])
				n.hi[j] = max(left.hi[j], right.hi[j])
			}
		}
		n.marked = false
		if lo != n.lo || hi != n.hi {
			first--
			w.changedNodes[first] = k
			w.area += n.area() - before
		}
	}
	count := copy(w.changedNodes, w.changedNodes[first:])
	w.changedNodes = w.changedNodes[:count]
}
