package render

import (
	"slices"

	"github.com/trogonengine/core/contracts/gfx"
)

// A change at the end of the final opaque draw leaves all surviving
// indices, pick IDs and indirect slots intact. Validate both streams
// before changing either. More general regrouping uses prepareInstances.
func (a *sceneState) resizeTail(r *Renderer, p *gfx.FramePacket) (bool, error) {
	old, n := len(r.order), len(p.Instances)
	if n-old != a.source.tail || n == 0 || n > int(r.instCap) || n > cap(r.instData)/instanceStride ||
		len(r.batches) == 0 || len(r.depthBatches) == 0 || r.resident.levels.requested || len(r.blended) != 0 ||
		r.instValid != old*instanceStride {
		return false, nil
	}
	b := &r.batches[len(r.batches)-1]
	depth := &r.depthBatches[len(r.depthBatches)-1]
	mat, m, ok := r.batchObjects(*b)
	if !ok || mat.blend || b.fading || b.job >= 0 || m.joints != 0 || m.morphs != nil || len(m.levels) != 0 ||
		depth.first != b.first || depth.count != b.count || b.first+b.count != uint32(old) || n <= int(b.first) {
		return false, nil
	}
	for i := n; i < old; i++ {
		if r.order[i] != int32(i) {
			return false, nil
		}
	}
	for i := old; i < n; i++ {
		in := &p.Instances[i]
		if in.Mesh != b.mesh || in.Material != b.material || in.Submesh != b.submesh || in.Palette != 0 || in.Fade != 0 ||
			in.Morphs.Count != 0 || [12]float32(in.Transform[:12]) == ([12]float32{}) || mirroredTransform(&in.Transform) != b.mirrored {
			return false, nil
		}
	}
	count := uint32(n) - b.first
	type stream struct {
		g    *gpuCasterStream
		slot uint32
	}
	streams := [...]stream{{&r.resident.stream, b.cameraSlot}, {&r.gpuCasters, depth.casterSlot}}
	for _, s := range streams {
		if s.slot != 0 && !s.g.canResizeLast(s.slot, b.count, count) {
			return false, nil
		}
	}
	for _, s := range streams {
		if s.slot != 0 {
			if err := s.g.resizeLast(r, *b, m, s.slot, count); err != nil {
				return false, err
			}
		}
	}
	b.count, depth.count = count, count
	r.resident.visible = false
	r.resident.count = n
	r.resident.stats.Reused = uint32(n)
	r.instValid = n * instanceStride
	r.instData = r.instData[:r.instValid]
	r.order = slices.Grow(r.order[:0], n)[:n]
	r.spheres = slices.Grow(r.spheres[:0], n)[:n]
	r.mirror = slices.Grow(r.mirror[:0], n)[:n]
	r.instLOD = slices.Grow(r.instLOD[:0], n)[:n]
	if len(r.morphs.states) != 0 {
		r.morphs.states = slices.Grow(r.morphs.states[:0], n)[:n]
		clear(r.morphs.states[min(old, n):])
	}
	a.slots = slices.Grow(a.slots[:0], n)[:n]
	for i := old; i < n; i++ {
		r.order[i], a.slots[i], r.mirror[i], r.instLOD[i] = int32(i), uint32(i), b.mirrored, 0
	}
	// Removed objects can uncover any map. A fresh atlas also covers
	// appended objects outside the previous projection.
	r.shadowCache.invalidate()
	if h := &r.shadowCache; h.enabled && len(h.batches) == len(r.depthBatches) {
		h.batches[len(h.batches)-1].count = count
	}
	return true, nil
}

func tailBlocks(n uint32) uint32 { return (n + casterLanes - 1) / casterLanes }

func (g *gpuCasterStream) canResizeLast(slot, old, count uint32) bool {
	return slot == g.stats.Batches && g.active >= tailBlocks(old) && int(g.active-tailBlocks(old)+tailBlocks(count)) <= len(g.blockData)/gpuCasterBlockSize
}

// Keep all full workgroups before the old/new boundary. A shrink at an
// exact workgroup boundary needs no descriptor upload at all.
func (g *gpuCasterStream) resizeLast(r *Renderer, b batch, m *mesh, slot, count uint32) error {
	base := g.active - tailBlocks(b.count)
	first := min(b.count, count) / casterLanes
	idx := batchRange(b, m)
	for block := first; block < tailBlocks(count); block++ {
		k := block * casterLanes
		job := gpuCasterBlock{Span: [4]uint32{b.first + k, min(casterLanes, count-k), b.first, slot - 1}, Draw: [4]uint32{idx.Count, idx.First}}
		job.Encode(g.blockData[int(base+block)*gpuCasterBlockSize:])
	}
	next := base + tailBlocks(count)
	if base+first < next {
		start := int(base+first) * gpuCasterBlockSize
		if err := r.dev.WriteBuffer(g.blocks, uint64(start), g.blockData[start:int(next)*gpuCasterBlockSize]); err != nil {
			return err
		}
	}
	g.active = next
	g.stats.Candidates = g.stats.Candidates - b.count + count
	return nil
}
