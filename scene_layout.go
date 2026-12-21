package render

import (
	"slices"

	"github.com/go-gl/mathgl/mgl32"
	"github.com/trogonengine/core/contracts/gfx"
)

// Insert shifts subsequent packet indices, including the IDs used by picking.
func (s *Scene) Insert(i int, in gfx.Instance) {
	if i == s.Len() {
		s.Add(in)
		return
	}
	if !s.full {
		s.startReorder()
		s.origin = slices.Insert(s.origin, i, -1)
		s.marked = slices.Insert(s.marked, i, true)
		s.reindexDirty()
	} else {
		s.version++
	}
	s.packet.Instances = slices.Insert(s.packet.Instances, i, in)
}

func (s *Scene) startReorder() {
	if s.origin != nil {
		return
	}
	s.origin = make([]int32, s.Len())
	for i := range s.origin {
		s.origin[i] = int32(i)
		if i >= s.Len()-s.tail {
			s.origin[i] = -1
		}
	}
	s.regroup = true
	s.tail = 0
}

func (s *Scene) reindexDirty() {
	s.dirty = s.dirty[:0]
	for i, changed := range s.marked {
		if changed {
			s.dirty = append(s.dirty, i)
		}
	}
	s.version++
}

// A topology edit can move packet IDs and packed slots independently.
// Retain bounds by original index and rebuild draw membership in the normal
// stable counting sort. Unmoved records need no new transform or upload.
type sceneLayout struct {
	active  bool
	bounds  []mgl32.Vec4
	winding []bool
}

func (a *sceneState) needsLayout() bool {
	s := a.source
	return s != nil && s.regroup
}
func (l *sceneLayout) old(s *Scene, i int) int32 {
	if s.origin == nil {
		return int32(i)
	}
	return s.origin[i]
}

func (l *sceneLayout) begin(r *Renderer, p *gfx.FramePacket) {
	a := &r.scenes
	r.resident.invalidate()
	r.resident.stats = GPUInstanceStats{}
	r.resident.levels.requested = false
	if a.source.probeBoxes || !a.patchable || len(p.Billboards) != 0 || len(p.Morphs) != 0 || len(p.Palettes) != 0 {
		return
	}
	for _, b := range r.batches {
		_, m, ok := r.batchObjects(b)
		if !ok || m.joints != 0 || m.morphs != nil || m.dynamic || len(m.levels) != 0 {
			return
		}
	}
	l.bounds = append(l.bounds[:0], r.spheres...)
	l.winding = append(l.winding[:0], r.mirror...)
	l.active = true
	r.shadowCache.invalidate()
}
