package render

import (
	"fmt"
	"github.com/go-gl/mathgl/mgl32"
	"github.com/trogonengine/core/contracts/gfx"
)

const motionShader = "trogon.motion"
const motionStride = instanceStride + 64

type motionPose struct {
	model   mgl32.Mat4
	mesh    gfx.MeshID
	submesh uint32
	lod     uint8
}

// Only tagged rigid parts enter this stream. Keep the main instance stride,
// culling, picking and static scenery uploads unchanged.
type motionStream struct {
	last, next map[uint64]motionPose
	batches    []batch
	data       []byte
	buf        gfx.BufferID
	capacity   int
}

func (s *motionStream) begin() {
	clear(s.next)
	s.batches = s.batches[:0]
	s.data = s.data[:0]
}

func (s *motionStream) finish(ok bool) {
	if ok {
		s.last, s.next = s.next, s.last
	} else {
		clear(s.last)
	}
}

func (s *motionStream) release(r *Renderer) {
	r.Defer(s.buf.Resource())
	*s = motionStream{}
}

func (s *motionStream) add(in *gfx.Instance, lod uint8, current []byte) error {
	if s.next == nil {
		s.next = make(map[uint64]motionPose)
	}
	if _, ok := s.next[in.MotionID]; ok {
		return fmt.Errorf("render: duplicate motion ID %d", in.MotionID)
	}
	s.next[in.MotionID] = motionPose{in.Transform, in.Mesh, in.Submesh, lod}
	prev := s.last[in.MotionID]
	if prev.mesh != in.Mesh || prev.submesh != in.Submesh || prev.lod != lod {
		prev.model = mgl32.Mat4{}
	}
	first := uint32(len(s.data) / motionStride)
	s.data = append(s.data, current...)
	s.data = append(s.data, make([]byte, 64)...)
	putFloats(s.data[len(s.data)-64:], prev.model[:])
	if n := len(s.batches); n > 0 {
		b := &s.batches[n-1]
		if b.mesh == in.Mesh && b.material == in.Material && b.submesh == in.Submesh && b.lod == lod {
			b.count++
			return nil
		}
	}
	s.batches = append(s.batches, batch{mesh: in.Mesh, material: in.Material, submesh: in.Submesh, lod: lod, first: first, count: 1, job: -1})
	return nil
}

func (s *motionStream) upload(r *Renderer) error {
	if len(s.data) == 0 {
		return nil
	}
	if len(s.data) > s.capacity {
		id, err := r.dev.CreateBuffer(&gfx.BufferDesc{Label: "motion.parts", Size: uint64(cap(s.data)), Usage: gfx.BufferVertex | gfx.BufferCopyDst, Tag: gfx.MemInstance})
		if err != nil {
			return err
		}
		r.Defer(s.buf.Resource())
		s.buf, s.capacity = id, cap(s.data)
	}
	return r.dev.WriteBuffer(s.buf, 0, s.data)
}

func motionKey() gfx.PipelineKey {
	k := fullscreenKey(motionShader, 0, hdrFormat)
	k.Depth = gfx.DepthState{Format: gfx.DepthFormatDefault, Compare: gfx.CompareEqual}
	return k
}

func (r *Renderer) drawMotion(ctx *gfx.PassContext, t *viewTargets) (bool, error) {
	h := &t.taa
	pipe, ready, failed := r.ready(motionKey())
	if failed {
		return false, errBuiltinFailed
	}
	if !ready {
		return false, nil
	}
	if h.velocity == 0 {
		id, err := r.dev.CreateTexture(&gfx.TextureDesc{Label: "motion.velocity", Width: t.bw, Height: t.bh, Format: hdrFormat, Usage: gfx.TextureRenderTarget | gfx.TextureSampled | gfx.TextureCopySrc, Tag: gfx.MemRenderTarget})
		if err != nil {
			return false, err
		}
		h.velocity = id
		for i := range h.frames {
			r.Defer(h.frames[i].input.Resource())
			h.frames[i].input = 0
			r.Defer(h.frames[i].pair.Resource())
			h.frames[i].pair = 0
		}
	}
	c := ctx.Cmds
	c.BeginPass(gfx.RenderPassDesc{Label: "motion.parts", Width: t.w, Height: t.h, Color: gfx.ColorAttachment{Target: h.velocity, Load: gfx.LoadClear}, HasDepth: true, Depth: gfx.DepthAttachment{Target: t.depth, Load: gfx.LoadKeep}})
	c.SetPipeline(pipe)
	c.SetBindGroup(0, ctx.FrameGroup)
	c.SetBindGroup(1, t.litGroup)
	for _, b := range r.motion.batches {
		mat, m, ok := r.batchObjects(b)
		if !ok || m.joints != 0 {
			continue
		}
		c.SetBindGroup(2, mat.group)
		c.SetVertexBuffer(0, m.vbuf, 0)
		c.SetVertexBuffer(1, r.motion.buf, uint64(b.first)*motionStride)
		c.SetIndexBuffer(m.ibuf, gfx.IndexUint32, 0)
		s := batchRange(b, m)
		c.DrawIndexed(s.Count, b.count, s.First, 0, 0)
	}
	c.EndPass()
	return true, nil
}
