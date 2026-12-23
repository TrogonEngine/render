package render

import (
	"slices"

	"github.com/trogonengine/core/contracts/gfx"
)

const particleMotionShader = "trogon.particle_motion"

func particleMotionKey() gfx.PipelineKey {
	k := fullscreenKey(particleMotionShader, 1, hdrFormat)
	k.Depth = gfx.ReverseZDepth(false)
	return k
}

func (r *Renderer) particleMotionProgram(disc string) *gfx.ShaderProgram {
	p := r.particleProgram(particleMotionShader, disc)
	p.Features = []string{"PARTICLE_MOTION", "WEIGHTED_MOTION"}
	v := &p.VertexLayouts[0][0]
	v.Stride = motionStride
	v.Attributes = append(v.Attributes,
		gfx.VertexAttribute{Format: gfx.VertexFloat32x3, Offset: 100, Location: 10},
		gfx.VertexAttribute{Format: gfx.VertexFloat32x2, Offset: 112, Location: 11},
		gfx.VertexAttribute{Format: gfx.VertexFloat32x3, Offset: 120, Location: 12},
		gfx.VertexAttribute{Format: gfx.VertexFloat32x3, Offset: 132, Location: 13},
		gfx.VertexAttribute{Format: gfx.VertexFloat32x2, Offset: 144, Location: 14})
	return p
}

type particleMotionRun struct {
	group        gfx.BindGroupID
	first, count uint32
}
type particleHistory struct {
	last, next  map[uint64]gfx.Billboard
	runs        []particleMotionRun
	records     []particleMotionRun
	front, back []particleMotionRun
}

func (h *particleHistory) finish(ok bool) {
	if ok {
		h.last, h.next = h.next, h.last
	} else {
		clear(h.last)
	}
	clear(h.next)
	h.runs = h.runs[:0]
}

// Keep billboard identities independent of instance slots and per-eye
// sorting. A recycled or ambiguous ID cannot supply a prior surface.
func (s *motionStream) addParticles(r *Renderer, p *gfx.FramePacket) {
	h := &s.particles
	for i := range p.Billboards {
		q := &p.Billboards[i]
		if q.MotionID == 0 {
			continue
		}
		look := lookOf(p, q)
		if look.Shader != 0 || look.Blend == gfx.ParticleAdditive {
			continue
		}
		if h.next == nil {
			h.next = make(map[uint64]gfx.Billboard)
		}
		if _, duplicate := h.next[q.MotionID]; duplicate {
			h.next[q.MotionID] = gfx.Billboard{}
			continue
		}
		h.next[q.MotionID] = *q
	}
	// Mixed ordered draws need to map per-eye sorted quads back into
	// the shared packet-order motion upload. Custom and additive IDs
	// have no entry.
	h.records = h.records[:0]
	if len(s.blended) > 0 && len(h.next) > 0 {
		h.records = slices.Grow(h.records, len(p.Billboards))[:len(p.Billboards)]
		clear(h.records)
	}
	for i := range p.Billboards {
		q := &p.Billboards[i]
		if q.MotionID == 0 {
			continue
		}
		look := lookOf(p, q)
		if look.Shader != 0 || look.Blend == gfx.ParticleAdditive {
			continue
		}
		old := h.last[q.MotionID]
		group := r.looks.texture(r, &look)
		n := len(h.runs)
		if n == 0 || h.runs[n-1].group != group {
			h.runs = append(h.runs, particleMotionRun{group: group, first: uint32(len(s.data) / motionStride)})
		}
		h.runs[len(h.runs)-1].count++
		base := len(s.data)
		if len(h.records) > 0 {
			h.records[i] = particleMotionRun{group: group, first: uint32(base / motionStride), count: 1}
		}
		s.data = append(s.data, make([]byte, motionStride)...)
		out := s.data[base:]
		putBillboard(out, q, look.Params, r.looks.slot(q.Look), 0)
		putFloats(out[100:], old.Position[:])
		putFloats(out[112:], old.HalfSize[:])
		putFloats(out[120:], old.Right[:])
		putFloats(out[132:], old.Up[:])
		putF32(out[144:], old.Spin)
		if h.next[q.MotionID].MotionID != 0 && old.MotionID != 0 && old.Emitter == q.Emitter && old.Seconds <= q.Seconds {
			putF32(out[148:], 1)
		}
	}
}

// A single motion run can straddle a pane. Rebuild just its draw ranges
// in the same sorted order as the two colour captures.
func (h *particleHistory) partition(r *Renderer, draws []transparentDraw, cut int) {
	h.front, h.back = h.front[:0], h.back[:0]
	if len(h.records) == 0 {
		return
	}
	for i, d := range draws {
		if d.group >= 0 {
			continue
		}
		rec := h.records[r.quadLayers[d.first].index]
		if rec.count == 0 {
			continue
		}
		runs := &h.back
		if i >= cut {
			runs = &h.front
		}
		if n := len(*runs); n > 0 {
			last := &(*runs)[n-1]
			if last.group == rec.group && last.first+last.count == rec.first {
				last.count++
				continue
			}
		}
		*runs = append(*runs, rec)
	}
}
