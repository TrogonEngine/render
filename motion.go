package render

import (
	"encoding/binary"
	"fmt"
	"github.com/go-gl/mathgl/mgl32"
	"github.com/trogonengine/core/contracts/gfx"
)

const motionShader = "trogon.motion"
const motionStride = instanceStride + 64

type motionPose struct {
	model          mgl32.Mat4
	mesh           gfx.MeshID
	submesh        uint32
	lod            uint8
	palette, morph uint32
}

// Only tagged opaque parts enter this stream. Keep the main instance stride,
// culling, picking and static scenery uploads unchanged.
type motionStream struct {
	slots           []uint32
	last, next      map[uint64]motionPose
	batches         []batch
	data            []byte
	resident        []byte
	buf             gfx.BufferID
	capacity        int
	joints, weights motionStorage
	skin            gfx.BindGroupID
	shapes          map[gfx.MeshID]gfx.BindGroupID
}

func (s *motionStream) begin() {
	clear(s.next)
	s.batches = s.batches[:0]
	s.data = s.data[:0]
}

func (s *motionStream) finish(ok bool) {
	s.joints.finish(ok)
	s.weights.finish(ok)
	if ok {
		s.last, s.next = s.next, s.last
	} else {
		clear(s.last)
	}
}

func (s *motionStream) release(r *Renderer) {
	s.releaseGroups(r)
	r.Defer(s.joints.buf.Resource())
	r.Defer(s.weights.buf.Resource())
	r.Defer(s.buf.Resource())
	*s = motionStream{}
}

func (s *motionStream) add(r *Renderer, p *gfx.FramePacket, in *gfx.Instance, lod uint8, current []byte, palette, shape uint32) error {
	mat, ok := r.material(in.Material)
	if !ok || mat.blend {
		return nil
	}
	m, ok := r.meshes.Get(meshHandle(in.Mesh))
	if !ok {
		return nil
	}
	// Previous-frame validity and the motion draw both need the selected
	// level. Reconstruct it for tagged slots only, without GPU readback.
	if r.resident.levels.requested && r.resident.lodEligible(r, p, m, mat) {
		i := binary.LittleEndian.Uint32(current[88:]) - 1
		lod = r.resident.levels.referenceLevel(r, in, m, int(i))
	}
	if s.next == nil {
		s.next = make(map[uint64]motionPose)
	}
	if _, ok := s.next[in.MotionID]; ok {
		return fmt.Errorf("render: duplicate motion ID %d", in.MotionID)
	}
	s.next[in.MotionID] = motionPose{model: in.Transform, mesh: in.Mesh, submesh: in.Submesh, lod: lod, palette: palette, morph: shape}
	prev := s.last[in.MotionID]
	valid := prev.mesh == in.Mesh && prev.submesh == in.Submesh && prev.lod == lod
	if !valid {
		prev = motionPose{}
	}
	first := uint32(len(s.data) / motionStride)
	s.data = append(s.data, current...)
	s.data = append(s.data, make([]byte, 64)...)
	record := s.data[len(s.data)-motionStride:]
	if m.joints != 0 {
		if err := s.joints.skin(p, r.animation.gpu, record, palette, prev, valid); err != nil {
			return err
		}
	} else {
		putFloats(record[instanceStride:], prev.model[:])
	}
	// A return to the base shape still has deformation velocity.
	morphed := shape != 0 || prev.morph != 0
	if morphed {
		if err := s.weights.morph(r.morphs.data, record, shape, prev.morph); err != nil {
			return err
		}
	}
	if n := len(s.batches); n > 0 {
		b := &s.batches[n-1]
		if b.mesh == in.Mesh && b.material == in.Material && b.submesh == in.Submesh && b.lod == lod && b.morphed == morphed {
			b.count++
			return nil
		}
	}
	s.batches = append(s.batches, batch{mesh: in.Mesh, material: in.Material, submesh: in.Submesh, lod: lod, first: first, count: 1, job: -1, morphed: morphed})
	return nil
}

func (s *motionStream) upload(r *Renderer) error {
	if len(s.data) == 0 {
		return nil
	}
	if err := s.uploadAnimation(r); err != nil {
		return err
	}
	if len(s.data) > s.capacity {
		id, err := r.dev.CreateBuffer(&gfx.BufferDesc{Label: "motion.parts", Size: uint64(cap(s.data)), Usage: gfx.BufferVertex | gfx.BufferCopyDst, Tag: gfx.MemInstance})
		if err != nil {
			return err
		}
		r.Defer(s.buf.Resource())
		s.buf, s.capacity = id, cap(s.data)
		s.resident = s.resident[:0]
	}
	return writeResidentRecords(r.dev, s.buf, &s.resident, s.data, motionStride)
}

func motionKey() gfx.PipelineKey {
	k := fullscreenKey(motionShader, 0, hdrFormat)
	k.Depth = gfx.DepthState{Format: gfx.DepthFormatDefault, Compare: gfx.CompareEqual}
	return k
}

func (r *Renderer) drawMotion(ctx *gfx.PassContext, t *viewTargets) (bool, error) {
	h := &t.taa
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
	var active gfx.PipelineID
	for _, b := range r.motion.batches {
		mat, m, ok := r.batchObjects(b)
		if !ok || mat.blend {
			continue
		}
		pipe, ready, failed := r.ready(m.key(motionKey(), b))
		if !ready {
			c.EndPass()
			if failed {
				return false, errBuiltinFailed
			}
			return false, nil
		}
		if pipe != active {
			c.SetPipeline(pipe)
			c.SetBindGroup(0, ctx.FrameGroup)
			c.SetBindGroup(1, t.litGroup)
			active = pipe
		}
		c.SetBindGroup(2, mat.group)
		if b.morphed {
			c.SetBindGroup(3, r.motion.shapes[b.mesh])
		} else if m.joints != 0 {
			c.SetBindGroup(3, r.motion.skin)
		}
		c.SetVertexBuffer(0, m.vbuf, 0)
		c.SetVertexBuffer(1, r.motion.buf, uint64(b.first)*motionStride)
		c.SetIndexBuffer(m.ibuf, gfx.IndexUint32, 0)
		s := batchRange(b, m)
		c.DrawIndexed(s.Count, b.count, s.First, 0, 0)
	}
	c.EndPass()
	return true, nil
}

// replay advances temporal history without repacking static scenery.
// A tag entering or leaving the stream changes its ordered subset.
func (s *motionStream) replay(r *Renderer, p *gfx.FramePacket) error {
	if a := r.scenes.source; a != nil && (a.motionLayout || a.tail != 0) {
		s.slots = s.slots[:0]
		for j, i := range r.order {
			if p.Instances[i].MotionID != 0 {
				s.slots = append(s.slots, uint32(j))
			}
		}
	}
	r.lod.reset(p, r.views)
	for _, j := range s.slots {
		i := r.order[j]
		off := int(j) * instanceStride
		current := r.instData[off : off+instanceStride]
		palette := binary.LittleEndian.Uint32(current[84:])
		shape := binary.LittleEndian.Uint32(current[96:])
		if err := s.add(r, p, &p.Instances[i], r.instLOD[i], current, palette, shape); err != nil {
			return err
		}
	}
	return nil
}
