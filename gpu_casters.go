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
	// ConditionalPages counts indirect decisions for sun cascades, fixed
	// local maps and virtual pages included in Layers.
	// No GPU readback is needed to report this upper bound.
	ConditionalPages uint32
}

func (r *Renderer) GPUShadowStats() GPUShadowStats { return r.gpuCasters.stats }

type gpuCasterStream struct {
	pages                     gpuShadowPages
	layout                    gfx.BindGroupLayoutID
	reset, compact            gfx.PipelineID
	bounds, blocks, out, args gfx.BufferID
	boundData, blockData      []byte
	active                    uint32
	slots                     uint64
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
	s.pages.free(r)
	if s.bounds == 0 {
		return
	}
	for i := range r.views {
		if s == &r.resident.stream {
			r.views[i].freeInstanceGroup(r)
		} else {
			r.views[i].freeCasterGroups(r)
		}
	}
	for _, id := range []gfx.BufferID{s.bounds, s.blocks, s.out, s.args} {
		r.Defer(id.Resource())
	}
	s.bounds, s.blocks, s.out, s.args = 0, 0, 0, 0
	s.boundData, s.blockData = nil, nil
	s.active, s.idle, s.slots = 0, 0, 0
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
	r.log.Warn("render: falling back to CPU batch culling", "err", err)
}

func (r *Renderer) gpuCasterSupported(size uint64) bool {
	return r.cfg.GPUShadowCulling && !r.gpuCasters.failed && r.dev.Caps().Backend != gfx.BackendSoftware &&
		r.limits.MaxStorageBuffersPerShaderStage >= 5 && size <= r.cullLimit() && r.checkWorkgroup("shadow culling", casterLanes, 1) == nil
}

func (s *gpuCasterStream) allocate(r *Renderer, slots uint64) error {
	label, entry := "caster", "cs_compact"
	if s == &r.resident.stream {
		label, entry = "camera", "cs_visible"
	}
	if s.layout == 0 {
		desc := layoutCasterCompute()
		if s == &r.resident.stream {
			desc = layoutCameraSortCompute()
		}
		var err error
		if s.layout, err = r.dev.CreateBindGroupLayout(&desc); err != nil {
			return err
		}
		if err := r.computePipelines("caster_compute.wgsl", "trogon."+label, []gfx.BindGroupLayoutID{s.layout}, map[string]*gfx.PipelineID{"cs_reset": &s.reset, entry: &s.compact}); err != nil {
			return err
		}
	}
	// Batches are disjoint. Rounding up to whole workgroups costs at
	// most one more block per batch.
	n := uint64(r.instCap)
	s.slots = slots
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
		id, err := r.dev.CreateBuffer(&gfx.BufferDesc{Label: label + "." + b.name, Size: b.size, Usage: gfx.BufferStorage | b.usage, Tag: gfx.MemInstance})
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
	return r.gpuCasters.prepare(r, p, r.depthBatches, r.hasShadowLights(p))
}

// Depth and camera passes use separate output buffers. Their batches can
// have different boundaries when adjacent depth ranges have been joined.
func (s *gpuCasterStream) prepare(r *Renderer, p *gfx.FramePacket, batches []batch, enabled bool) error {
	camera := s == &r.resident.stream
	previous := s.active
	s.active, s.stats = 0, GPUShadowStats{}
	if !s.enabled {
		return nil
	}
	var bounds, jobs instanceUploads
	minimum := gpuCasterMinBatch
	slots := uint64(r.instCap) / gpuCasterMinBatch
	// A retained map cannot accept a direct draw. Give small batches
	// indirect slots too when GPU invalidation is available. Round up
	// the allocation so splitting a draw rarely replaces live buffers.
	if !camera && r.canTestShadowChanges(p) {
		minimum = 1
		slots = max(1, slots)
		for slots < uint64(len(batches)) {
			slots *= 2
		}
		slots = min(slots, uint64(r.instCap), r.limits.MaxComputeWorkgroupsPerDimension)
	}
	if len(r.order) >= minimum && enabled {
		if s.bounds != 0 && s.slots < slots {
			s.releaseBuffers(r)
			previous = 0
		}
		for i := range batches {
			b := &batches[i]
			if camera {
				b.cameraSlot = 0
			} else {
				b.casterSlot = 0
				// A compacted batch has one index range. GPU-selected LOD
				// requires a separate range for each original slot.
				if b.cameraSlot&cameraLODFlag != 0 {
					continue
				}
			}
			if b.count < uint32(minimum) {
				continue
			}
			mat, m, ok := r.batchObjects(*b)
			if !ok || (!camera && mat.noCast) || (camera && !r.resident.cameraCandidate(r, p, b, mat, m)) {
				continue
			}
			blocks := (b.count + casterLanes - 1) / casterLanes
			if uint64(s.active+blocks) > r.limits.MaxComputeWorkgroupsPerDimension {
				continue
			}
			if s.bounds == 0 {
				if err := s.allocate(r, slots); err != nil {
					s.disable(r, err)
					return nil
				}
			}
			if camera && mat.blend && !r.resident.ensureSort(r, b.count, s.active) {
				continue
			}
			idx := batchRange(*b, m)
			for k := uint32(0); k < b.count; k += casterLanes {
				job := gpuCasterBlock{Span: [4]uint32{b.first + k, min(casterLanes, b.count-k), b.first, s.stats.Batches}, Draw: [4]uint32{idx.Count + b.extraIndices, idx.First}}
				if camera && mat.blend {
					job.Draw[2] = b.count
				}
				// Only a matching job guarantees that its entire input range
				// was populated last frame. This also covers gaps between
				// eligible batches and newly allocated scratch buffers.
				at := int(s.active) * gpuCasterBlockSize
				dst := (*[gpuCasterBlockSize]byte)(s.blockData[at:])
				var encoded [gpuCasterBlockSize]byte
				job.Encode(encoded[:])
				// The camera header points straight to the translucent job.
				// Its index is finalized once all batches have been seen.
				if camera && s.active == 0 {
					copy(encoded[28:], dst[28:])
				}
				changed := s.active >= previous || *dst != encoded
				if changed {
					*dst = encoded
					jobs.add(at, at+gpuCasterBlockSize)
				}
				for j := job.Span[0]; j < job.Span[0]+job.Span[1]; j++ {
					index := r.order[j]
					sphere := r.spheres[index]
					if camera {
						sphere[3] = cameraRadius(sphere[3], &p.Instances[index].Transform, m)
					}
					offset := int(j) * 16
					if updateRecord16(s.boundData[offset:], sphere[0], sphere[1], sphere[2], math.Float32bits(sphere[3])) || changed {
						bounds.add(offset, offset+16)
					}
				}
				s.active++
			}
			s.stats.Batches++
			s.stats.Candidates += b.count
			if camera {
				b.cameraSlot = s.stats.Batches
			} else {
				b.casterSlot = s.stats.Batches
			}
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
	if camera && r.resident.sortActive {
		var address [4]byte
		putU32(address[:], r.resident.sortBlock)
		if h := (*[4]byte)(s.blockData[28:]); *h != address {
			*h = address
			if jobs.count == 0 {
				jobs.add(28, 32)
			} else {
				jobs.spans[0].start = 0
			}
		}
	}
	if camera && (bounds.count != 0 || jobs.count != 0 || s.active != previous) {
		r.resident.visible = false
	}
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

func (r *Renderer) ensureCasterGroup(t *viewTargets, layer int) bool {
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
	return true
}

// Reset instance counts even when a conditional page is retained. A zero
// indirect dispatch then leaves every indexed draw with zero instances.
func (r *Renderer) dispatchCasters(ctx *gfx.PassContext, t *viewTargets, layer, conditional int) bool {
	if !r.ensureCasterGroup(t, layer) {
		return false
	}
	s := &r.gpuCasters
	c := ctx.Cmds
	for _, pipe := range [...]gfx.PipelineID{s.reset, s.compact} {
		c.BeginCompute()
		c.SetPipeline(pipe)
		c.SetBindGroup(0, t.casterGroups[layer])
		if pipe == s.compact && conditional >= 0 {
			c.DispatchIndirect(s.pages.args, uint64(conditional)*pageArgumentBytes+16)
		} else {
			c.Dispatch(s.active, 1, 1)
		}
		c.EndPass()
	}
	s.stats.Layers++
	return true
}
