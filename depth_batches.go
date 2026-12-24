package render

import (
	"math"

	"github.com/trogonengine/core/contracts/gfx"
)

// prepareDepthBatches joins consecutive opaque submeshes for depth-only
// shaders, of one instance or of several drawn alike (each part's batch
// holding the same instances, in packet order). They read position, joint and
// morph data, never material, picking ID or tint. Keep the original batches for colour, picking and
// cluster culling. The same list serves every light and camera.
func (r *Renderer) prepareDepthBatches(p *gfx.FramePacket) {
	r.depthBatches = r.depthBatches[:0]
	r.blended = r.blended[:0]
	for _, b := range r.batches {
		if mat, ok := r.material(b.material); ok && mat.blend {
			if !b.shadowOnly {
				r.blended = append(r.blended, b)
			}
			if !mat.noCast {
				b.shadowOnly = true
				r.depthBatches = append(r.depthBatches, b)
			}
			continue
		}
		if n := len(r.depthBatches); n > 0 && (r.table.joinDepth(r, &r.depthBatches[n-1], &b) || r.joinDepth(p, &r.depthBatches[n-1], b)) {
			continue
		}
		r.depthBatches = append(r.depthBatches, b)
	}
}

func (r *Renderer) joinDepth(p *gfx.FramePacket, prev *batch, b batch) bool {
	if prev.shadowOnly != b.shadowOnly || prev.fading || b.fading || prev.mesh != b.mesh || prev.count != b.count || prev.job >= 0 || b.job >= 0 || prev.mirrored != b.mirrored || prev.morphed != b.morphed || prev.submesh == b.submesh {
		return false
	}
	for k := range b.count {
		a, d := &p.Instances[r.order[prev.first+k]], &p.Instances[r.order[b.first+k]]
		if a.Transform != d.Transform || a.Palette != d.Palette || a.Channels != d.Channels || b.morphed && (a.Morphs != d.Morphs || a.Play != d.Play) {
			return false
		}
	}
	mat, m, ok := r.batchObjects(b)
	other, found := r.material(prev.material)
	if !ok || !found || mat.blend || other.blend || mat.mask || other.mask || mat.lit.Cull != other.lit.Cull || mat.wind != other.wind || mat.noCast != other.noCast || len(m.levels) != 0 {
		return false
	}
	first, next := m.submeshes[prev.submesh], m.submeshes[b.submesh]
	if uint64(first.First)+uint64(first.Count)+uint64(prev.extraIndices) != uint64(next.First) || uint64(next.First)+uint64(next.Count) > math.MaxUint32 {
		return false
	}
	prev.extraIndices += next.Count
	prev.extraParts++
	return true
}

// One bounded staging area per renderer. Every fragmented light face,
// cascade, probe and view in a submission appends to it. Once full, keep
// drawing runs from the original buffer. Never evict earlier draws.
const casterCapacity = 2048

type casterRun struct{ first, count uint32 }
type casterStream struct {
	runs        []casterRun
	buf         gfx.BufferID
	data        []byte
	unavailable bool
}

func (r *Renderer) compactCasters(count uint32) (first uint32, ok bool) {
	s := &r.casters
	first = uint32(len(s.data) / instanceStride)
	if s.unavailable || count > casterCapacity-first {
		return 0, false
	}
	if s.buf == 0 {
		const size = casterCapacity * instanceStride
		buf, err := r.dev.CreateBuffer(&gfx.BufferDesc{Label: "shadow.instances", Size: size, Usage: gfx.BufferVertex | gfx.BufferCopyDst, Tag: gfx.MemInstance})
		if err != nil {
			s.unavailable = true
			return 0, false
		}
		s.buf = buf
		s.data = make([]byte, 0, size)
	}
	for _, run := range s.runs {
		lo := int(run.first) * instanceStride
		hi := lo + int(run.count)*instanceStride
		s.data = append(s.data, r.instData[lo:hi]...)
	}
	return first, true
}
