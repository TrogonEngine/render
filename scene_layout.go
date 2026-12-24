package render

import (
	"cmp"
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
// Retain bounds by original index and merge just the edited records into
// the existing sorted runs. Unmoved records keep their transforms and IDs.
type sceneLayout struct {
	active        bool
	bounds        []mgl32.Vec4
	winding       []bool
	remap, kept   []int32
	retained      []bool
	runs, changed []layoutEntry
	ends          []int
}
type layoutEntry struct {
	key   groupKey
	index int32 // end of a retained run or the index of one changed record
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
	if !a.ordered {
		return
	}
	s := a.source
	n := len(p.Instances)
	l.changed = l.changed[:0]
	l.kept = l.kept[:0]
	l.runs = l.runs[:0]
	l.retained = slices.Grow(l.retained[:0], n)[:n]
	clear(l.retained)
	// Remap old packet indices monotonically. Deletions correspond to
	// missing indices, so the surviving members of each run stay sorted.
	if s.origin != nil {
		l.remap = slices.Grow(l.remap[:0], len(r.order))[:len(r.order)]
		clear(l.remap)
		for i, old := range s.origin {
			if old >= 0 {
				l.remap[old] = int32(i) + 1
			}
		}
	}
	for _, b := range r.batches {
		mat, m, ok := r.batchObjects(b)
		if !ok || m.dynamic && !m.streamed() || len(m.levels) > 0 {
			continue
		}
		start := len(l.kept)
		for _, old := range r.order[b.first : b.first+b.count] {
			i := old
			if s.origin != nil {
				i = l.remap[old] - 1
			}
			if i < 0 || int(i) >= n || s.marked[i] {
				continue
			}
			in := &p.Instances[i]
			// Weight offsets can shift when a preceding part is removed. Pack
			// these users in packet order, keeping unrelated rigid runs intact.
			if in.Morphs.Count != 0 || in.Palette != 0 && (len(s.joints) != 0 || s.palettesChanged) {
				continue
			}
			l.kept = append(l.kept, i)
			l.retained[i] = true
		}
		if len(l.kept) > start {
			key := newGroupKey(&p.Instances[l.kept[start]], b.lod, b.mirrored, false)
			key.sub |= uint64(mat.tableClass) << 48
			l.runs = append(l.runs, layoutEntry{key, int32(len(l.kept))})
		}
	}
	if s.origin != nil || n > cap(r.spheres) || n > cap(r.mirror) {
		l.bounds = append(l.bounds[:0], r.spheres...)
		l.winding = append(l.winding[:0], r.mirror...)
	} else {
		l.bounds, l.winding = l.bounds[:0], l.winding[:0]
	}
	l.active = true
	r.shadowCache.invalidate()
}

// merge places new draw keys among the retained runs. Within a group,
// packet index is the stable tie breaker used for picking and transparency.
func (l *sceneLayout) merge(order []int32) []int32 {
	slices.SortFunc(l.changed, func(a, b layoutEntry) int {
		if v := compareGroupKeys(a.key, b.key); v != 0 {
			return v
		}
		return cmp.Compare(a.index, b.index)
	})
	order = slices.Grow(order[:0], len(l.kept)+len(l.changed))
	l.ends = l.ends[:0]
	edits := l.changed
	start := 0

	for _, run := range l.runs {
		for len(edits) > 0 && compareGroupKeys(edits[0].key, run.key) < 0 {
			key := edits[0].key
			for len(edits) > 0 && edits[0].key == key {
				order = append(order, edits[0].index)
				edits = edits[1:]
			}
			l.ends = append(l.ends, len(order))
		}
		part := l.kept[start:run.index]
		start = int(run.index)
		for len(edits) > 0 && edits[0].key == run.key {
			pos, _ := slices.BinarySearch(part, edits[0].index)
			order = append(order, part[:pos]...)
			order = append(order, edits[0].index)
			part = part[pos:]
			edits = edits[1:]
		}
		order = append(order, part...)
		l.ends = append(l.ends, len(order))
	}
	for len(edits) > 0 {
		key := edits[0].key
		for len(edits) > 0 && edits[0].key == key {
			order = append(order, edits[0].index)
			edits = edits[1:]
		}
		l.ends = append(l.ends, len(order))
	}
	return order
}

// reconcileSplice recognizes an insertion/deletion in a complete packet
// even if the last record changed too. Find the split that preserves the
// most records across the old and shifted alignments. A tie prefers the
// shortest shifted suffix so a pure tail change can still use resizeTail.
// Normal comparison reconciles any edits on either side of the split.
func (s *Scene) reconcileSplice(instances []gfx.Instance) {
	old := s.packet.Instances
	if len(old) == len(instances) || s.full || len(old) == 0 || len(instances) == 0 {
		return
	}
	n := min(len(old), len(instances))
	removed, added := len(old)-n, len(instances)-n
	pos, best, gain := n, 0, 0
	for i := n - 1; i >= 0; i-- {
		if old[i+removed] == instances[i+added] {
			gain++
		}
		if old[i] == instances[i] {
			gain--
		}
		if gain > best {
			pos, best = i, gain
		}
	}
	if pos == n {
		return
	}
	s.startReorder()
	end, next := pos+removed, pos+added
	s.packet.Instances = slices.Replace(old, pos, end, instances[pos:next]...)
	if end > next {
		s.origin = slices.Delete(s.origin, pos, end)
		s.marked = slices.Delete(s.marked, pos, end)
	} else {
		n := next - pos
		s.origin = slices.Grow(s.origin, n)[:len(instances)]
		s.marked = slices.Grow(s.marked, n)[:len(instances)]
		copy(s.origin[next:], s.origin[pos:len(old)])
		copy(s.marked[next:], s.marked[pos:len(old)])
		for i := pos; i < next; i++ {
			s.origin[i] = -1
			s.marked[i] = true
		}
	}
	s.reindexDirty()
}
