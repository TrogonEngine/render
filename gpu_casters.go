package render

import (
	"math"

	"github.com/trogonengine/core/contracts/gfx"
)

const (
	casterLanes       = 64
	gpuCasterMinBatch = 256
	casterDrawBytes   = 20
)

// GPUShadowStats reports the workload of the most recent frame. Counts
// are before GPU rejection. RenderStats.CulledCasters remains CPU only.
type GPUShadowStats struct {
	Batches, Candidates, Layers uint32
}

func (r *Renderer) GPUShadowStats() GPUShadowStats { return r.gpuCasters.stats }

type gpuCasterStream struct {
	layout                    gfx.BindGroupLayoutID
	reset, compact            gfx.PipelineID
	bounds, blocks, out, args gfx.BufferID
	boundData, blockData      []byte
	active                    uint32
	idle                      int
	enabled, failed           bool
	stats                     GPUShadowStats
}

func (t *viewTargets) freeCasterGroups(r *Renderer) {
	for _, g := range t.casterGroups {
		r.Defer(g.Resource())
	}
	t.casterGroups = nil
}

func (s *gpuCasterStream) releaseBuffers(r *Renderer) {
	if s.bounds == 0 {
		return
	}
	for i := range r.views {
		r.views[i].freeCasterGroups(r)
	}
	for _, id := range []gfx.BufferID{s.bounds, s.blocks, s.out, s.args} {
		r.Defer(id.Resource())
	}
	s.bounds, s.blocks, s.out, s.args = 0, 0, 0, 0
	s.boundData, s.blockData = nil, nil
	s.active, s.idle = 0, 0
}

func (s *gpuCasterStream) free(r *Renderer) {
	s.releaseBuffers(r)
	r.Defer(s.reset.Resource())
	r.Defer(s.compact.Resource())
	r.Defer(s.layout.Resource())
	*s = gpuCasterStream{}
}

func (s *gpuCasterStream) disable(r *Renderer, err error) {
	s.free(r)
	s.failed = true
	r.log.Warn("render: falling back to CPU shadow culling", "err", err)
}

func (r *Renderer) gpuCasterSupported(size uint64) bool {
	return r.cfg.GPUShadowCulling && !r.gpuCasters.failed && r.dev.Caps().Backend != gfx.BackendSoftware &&
		r.limits.MaxStorageBuffersPerShaderStage >= 5 && size <= r.cullLimit() && r.checkWorkgroup("shadow culling", casterLanes, 1) == nil
}

func (s *gpuCasterStream) allocate(r *Renderer) error {
	if s.layout == 0 {
		desc := layoutCasterCompute()
		var err error
		if s.layout, err = r.dev.CreateBindGroupLayout(&desc); err != nil {
			return err
		}
		if err := r.computePipelines("caster_compute.wgsl", "trogon.caster", []gfx.BindGroupLayoutID{s.layout}, map[string]*gfx.PipelineID{"cs_reset": &s.reset, "cs_compact": &s.compact}); err != nil {
			return err
		}
	}
	// Batches are disjoint. Rounding up to whole workgroups costs at
	// most one more block per batch.
	n := uint64(r.instCap)
	slots := n / gpuCasterMinBatch
	blocks := min(n/casterLanes+slots, r.limits.MaxComputeWorkgroupsPerDimension)
	for _, b := range []struct {
		dst   *gfx.BufferID
		name  string
		size  uint64
		usage gfx.BufferUsage
	}{
		{&s.bounds, "bounds", 16 * n, gfx.BufferCopyDst},
		{&s.blocks, "blocks", gpuCasterBlockSize * blocks, gfx.BufferCopyDst},
		{&s.out, "instances", instanceStride * n, gfx.BufferVertex},
		{&s.args, "args", casterDrawBytes * slots, gfx.BufferIndirect | gfx.BufferCopySrc},
	} {
		id, err := r.dev.CreateBuffer(&gfx.BufferDesc{Label: "caster." + b.name, Size: b.size, Usage: gfx.BufferStorage | b.usage, Tag: gfx.MemInstance})
		if err != nil {
			return err
		}
		*b.dst = id
	}
	s.boundData = make([]byte, n*16)
	s.blockData = make([]byte, blocks*gpuCasterBlockSize)
	return nil
}

func (r *Renderer) prepareGPUCasters(p *gfx.FramePacket) error {
	s := &r.gpuCasters
	previous := s.active
	s.active, s.stats = 0, GPUShadowStats{}
	if !s.enabled {
		return nil
	}
	var bounds, jobs instanceUploads
	if len(r.order) >= gpuCasterMinBatch && r.hasShadowLights(p) {
		for i := range r.depthBatches {
			b := &r.depthBatches[i]
			if b.count < gpuCasterMinBatch {
				continue
			}
			mat, m, ok := r.batchObjects(*b)
			if !ok || mat.noCast {
				continue
			}
			blocks := (b.count + casterLanes - 1) / casterLanes
			if uint64(s.active+blocks) > r.limits.MaxComputeWorkgroupsPerDimension {
				continue
			}
			if s.bounds == 0 {
				if err := s.allocate(r); err != nil {
					s.disable(r, err)
					return nil
				}
			}
			idx := batchRange(*b, m)
			for k := uint32(0); k < b.count; k += casterLanes {
				job := gpuCasterBlock{Span: [4]uint32{b.first + k, min(casterLanes, b.count-k), b.first, s.stats.Batches}, Draw: [4]uint32{idx.Count + b.extraIndices, idx.First}}
				// Only a matching job guarantees that its entire input range
				// was populated last frame. This also covers gaps between
				// eligible batches and newly allocated scratch buffers.
				at := int(s.active) * gpuCasterBlockSize
				dst := (*[gpuCasterBlockSize]byte)(s.blockData[at:])
				var encoded [gpuCasterBlockSize]byte
				job.Encode(encoded[:])
				changed := s.active >= previous || *dst != encoded
				if changed {
					*dst = encoded
					jobs.add(at, at+gpuCasterBlockSize)
				}
				for j := job.Span[0]; j < job.Span[0]+job.Span[1]; j++ {
					sphere := &r.spheres[r.order[j]]
					offset := int(j) * 16
					if updateRecord16(s.boundData[offset:], sphere[0], sphere[1], sphere[2], math.Float32bits(sphere[3])) || changed {
						bounds.add(offset, offset+16)
					}
				}
				s.active++
			}
			s.stats.Batches++
			s.stats.Candidates += b.count
			b.casterSlot = s.stats.Batches
		}
	}
	if s.active == 0 {
		if s.bounds != 0 {
			s.idle++
			if s.idle >= instanceTrimFrames {
				s.releaseBuffers(r)
			}
		}
		return nil
	}
	s.idle = 0
	if err := bounds.write(r.dev, s.bounds, s.boundData); err != nil {
		s.active = 0
		return err
	}
	if err := jobs.write(r.dev, s.blocks, s.blockData); err != nil {
		s.active = 0
		return err
	}
	return nil
}

// Reuse scratch only after the previous layer's indirect draws. The
// pass boundaries also order counter reset before compaction.
func (r *Renderer) dispatchCasters(ctx *gfx.PassContext, t *viewTargets, layer int) bool {
	s := &r.gpuCasters
	if s.active == 0 {
		return false
	}
	if t.casterGroups == nil {
		t.casterGroups = make([]gfx.BindGroupID, len(t.shadowU))
	}
	if t.casterGroups[layer] == 0 {
		entries := casterComputeBindings{CasterView: t.shadowU[layer], CasterBlocks: s.blocks, CasterBounds: s.bounds, CasterSource: r.instBuf, CasterOutput: s.out, CasterArgs: s.args}
		g, err := r.dev.CreateBindGroup(&gfx.BindGroupDesc{Label: "caster.compute", Layout: s.layout, Entries: entries.entries()})
		if err != nil {
			s.disable(r, err)
			return false
		}
		t.casterGroups[layer] = g
	}
	c := ctx.Cmds
	for _, pipe := range [...]gfx.PipelineID{s.reset, s.compact} {
		c.BeginCompute()
		c.SetPipeline(pipe)
		c.SetBindGroup(0, t.casterGroups[layer])
		c.Dispatch(s.active, 1, 1)
		c.EndPass()
	}
	s.stats.Layers++
	return true
}
