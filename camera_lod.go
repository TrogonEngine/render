package render

import (
	"slices"

	"github.com/go-gl/mathgl/mgl32"
	"github.com/trogonengine/core/contracts/gfx"
)

// Per-draw LOD commands occupy a different buffer from compacted camera
// batches. Their high bit distinguishes them without changing batch size.
const (
	cameraLODFlag   uint32 = 1 << 31
	cameraLODViews         = 8
	cameraLODHeader        = (1 + 5*cameraLODViews) * 16
)

// Deformation can change both the radius used to estimate distance and
// the geometric error itself. Capture the values calculated while packing
// the instance, before batches are sorted into draw order.
type cameraDeform struct {
	grow, spread, stretch float32
}

type cameraLevels struct {
	deformations             []cameraDeform
	layout                   gfx.BindGroupLayoutID
	pipeline                 gfx.PipelineID
	group                    gfx.BindGroupID
	input, args              gfx.BufferID
	capacity, used           int
	staging, mirror          []byte
	requested, failed, dirty bool
	active, batches          uint32
	casts                    bool
	shadowViews              []lodView
	idle                     int
}

func (g *cameraLevels) free(r *Renderer) {
	r.Defer(g.group.Resource())
	r.Defer(g.input.Resource())
	r.Defer(g.args.Resource())
	r.Defer(g.pipeline.Resource())
	r.Defer(g.layout.Resource())
	*g = cameraLevels{}
}

func (g *cameraLevels) ensure(r *Renderer, n, size int) error {
	if g.capacity >= n && len(g.staging) >= size {
		return nil
	}
	g.free(r)
	desc := layoutCameraLod()
	var err error
	if g.layout, err = r.dev.CreateBindGroupLayout(&desc); err != nil {
		return err
	}
	if err = r.computePipelines("camera_lod.wgsl", "trogon.camera.lod", []gfx.BindGroupLayoutID{g.layout}, map[string]*gfx.PipelineID{"cs_lod": &g.pipeline}); err != nil {
		return err
	}
	if g.input, err = r.dev.CreateBuffer(&gfx.BufferDesc{Label: "camera.lod.input", Size: uint64(size), Usage: gfx.BufferStorage | gfx.BufferCopyDst, Tag: gfx.MemInstance}); err != nil {
		return err
	}
	if g.args, err = r.dev.CreateBuffer(&gfx.BufferDesc{Label: "camera.lod.args", Size: 2 * uint64(n) * casterDrawBytes, Usage: gfx.BufferStorage | gfx.BufferIndirect | gfx.BufferCopySrc, Tag: gfx.MemInstance}); err != nil {
		return err
	}
	entries := cameraLodBindings{LodInput: g.input, LodArgs: g.args}
	if g.group, err = r.dev.CreateBindGroup(&gfx.BindGroupDesc{Label: "camera.lod", Layout: g.layout, Entries: entries.entries()}); err != nil {
		return err
	}
	g.staging = make([]byte, size)
	g.capacity = n
	return nil
}

// Reserve all resources before omitting CPU level selection. Unsupported
// meshes keep their meshlet history or their CPU levels.
func (s *residentInstances) gpuLOD(r *Renderer, p *gfx.FramePacket, m *mesh, mat *material, found bool, i int, shape morphed, stretch float32) bool {
	g := &s.levels
	if !found || !s.lodEligible(r, p, m, mat) || g.failed {
		return false
	}
	if !g.requested && !g.reserve(r, p) {
		return false
	}
	if len(g.deformations) != 0 {
		g.deformations[i] = cameraDeform{shape.grow, shape.spread, stretch}
	}
	return true
}

func (g *cameraLevels) reserve(r *Renderer, p *gfx.FramePacket) bool {
	f := r.dev.Caps().Features
	if !f.Has(gfx.FeatureIndirectFirstInstance) || !f.Has(gfx.FeatureMultiDrawIndirect) {
		return false
	}
	n := len(p.Instances)
	stride := uint64(32)
	if len(p.Joints) != 0 || len(p.Morphs) != 0 || len(p.Plays) != 0 {
		stride += 16
	}
	size := uint64(cameraLODHeader) + uint64(n)*stride + uint64(min(n, r.meshes.Len()))*(1+gfx.MaxMeshLODs)*16
	if 2*uint64(n)*casterDrawBytes > r.cullLimit() || size > r.cullLimit() || size > uint64(^uint(0)>>1) || (uint64(n)+casterLanes-1)/casterLanes > r.limits.MaxComputeWorkgroupsPerDimension {
		return false
	}
	if err := g.ensure(r, n, int(size)); err != nil {
		g.free(r)
		g.failed = true
		r.log.Warn("render: using CPU level selection", "err", err)
		return false
	}
	g.deformations = g.deformations[:0]
	if stride > 32 {
		g.deformations = slices.Grow(g.deformations, n)[:n]
	}
	g.requested = true
	return true
}

func (s *residentInstances) lodEligible(r *Renderer, p *gfx.FramePacket, m *mesh, mat *material) bool {
	if !s.allowLOD || len(m.levels) < 2 || m.dynamic || mat.blend || !mat.rigid {
		return false
	}
	for _, level := range m.levels {
		if level.meshlets {
			return false
		}
	}
	return true
}

func (g *cameraLevels) prepare(r *Renderer, p *gfx.FramePacket, reuse bool) error {
	if !g.requested {
		g.active, g.batches = 0, 0
		if g.input != 0 {
			g.idle++
			if g.idle >= instanceTrimFrames {
				g.free(r)
			}
		}
		return nil
	}
	g.idle = 0
	stride := 32
	if len(g.deformations) != 0 {
		stride += 16
	}
	if !reuse {
		g.active, g.batches, g.casts = 0, 0, false
		// Draw order is mesh-major. Materials of one mesh share its level table.
		table := cameraLODHeader + len(p.Instances)*stride
		var last gfx.MeshID
		base := uint32(0)
		for i := range r.batches {
			b := &r.batches[i]
			mat, m, ok := r.batchObjects(*b)
			if !ok || !r.resident.lodEligible(r, p, m, mat) {
				continue
			}
			if b.mesh != last {
				last = b.mesh
				base = uint32(table / 16)
				for _, l := range m.levels {
					putF32(g.staging[table:], l.err)
					putU32(g.staging[table+4:], l.count)
					putU32(g.staging[table+8:], l.first)
					putU32(g.staging[table+12:], uint32(len(m.levels)-1))
					table += 16
				}
			}
			g.casts = g.casts || !mat.noCast
			b.cameraSlot = cameraLODFlag | g.active
			g.batches++
			for j := range b.count {
				idx := r.order[b.first+j]
				model := &p.Instances[idx].Transform
				scale := maxScale(*model)
				sphere := r.spheres[idx]
				sphere[3] = cameraRadius(sphere[3], model, m)
				out := g.staging[cameraLODHeader+int(g.active)*stride:]
				radius := m.radius
				if len(g.deformations) != 0 {
					d := g.deformations[idx]
					radius += d.grow
					putF32(out[32:], d.spread)
					putF32(out[36:], d.stretch)
					clear(out[40:48])
				}
				putFloats(out, sphere[:])
				putF32(out[16:], scale)
				putF32(out[20:], scale*radius)
				putU32(out[24:], base)
				putU32(out[28:], b.first+j)
				g.active++
			}
		}
		g.used = table
		g.dirty = true
	} else {
		r.lod.reset(p, r.views)
	}
	if g.active == 0 {
		return nil
	}
	var header [cameraLODHeader]byte
	putU32(header[:], g.active)
	putU32(header[4:], uint32(len(r.lod.views)))
	putU32(header[8:], cameraLODHeader/16)
	putU32(header[12:], uint32(stride/16))
	j := 0
	for i := range p.Views {
		v := &p.Views[i]
		if v.Target != gfx.TargetSurface && (v.Width == 0 || v.Height == 0) {
			continue
		}
		if v.Target == gfx.TargetSurface && v.Height == 0 && (i >= len(r.views) || r.views[i].h == 0) {
			continue
		}
		lv := r.lod.views[j]
		out := header[16+80*j:]
		putFloats(out, lv.eye[:])
		putF32(out[12:], lv.scale)
		vp := v.Proj.Mul4(v.View)
		putFloats(out[16:], vp[:])
		j++
	}
	if *(*[cameraLODHeader]byte)(g.staging) != header {
		copy(g.staging, header[:])
		g.dirty = true
	}
	if g.dirty {
		// GPU levels can change with the camera without changing packed
		// geometry or the CPU batch identity used by the shadow cache.
		if g.casts && r.resident.shadowLights && !slices.Equal(g.shadowViews, r.lod.views) {
			g.shadowViews = append(g.shadowViews[:0], r.lod.views...)
			r.shadowCache.invalidate()
		}
		// When the scene has not changed, only the view header can differ.
		end := g.used
		if reuse {
			end = cameraLODHeader
		}
		return writeResidentRecords(r.dev, g.input, &g.mirror, g.staging[:end], 16)
	}
	return nil
}

func (g *cameraLevels) dispatch(r *Renderer) {
	if g.active == 0 || !g.dirty {
		return
	}
	c := &r.cmds
	c.BeginCompute()
	c.SetPipeline(g.pipeline)
	c.SetBindGroup(0, g.group)
	c.Dispatch((g.active+casterLanes-1)/casterLanes, 1, 1)
	c.EndPass()
	r.resident.stats.Dispatches++
	g.dirty = false
}

// Light and probe frusta include geometry outside every camera. The
// second stream shares the selected ranges, without camera rejection.
func (g *cameraLevels) draw(r *Renderer, b batch, m *mesh, all bool) {
	slot := b.cameraSlot &^ cameraLODFlag
	if all {
		slot += g.active
	}
	c := &r.cmds
	c.SetVertexBuffer(1, r.instBuf, 0)
	c.SetIndexBuffer(m.ibuf, gfx.IndexUint32, 0)
	c.MultiDrawIndexedIndirect(g.args, uint64(slot)*casterDrawBytes, b.count)
}

// Picking and decal filtering must keep the original packet indices.
// LOD emits one command per packed slot, so any contiguous subrange
// can reuse the exact same geometry as the corresponding colour draw.
// Other indirect streams compact instances and cannot be sliced this way.
func (r *Renderer) drawCameraRun(b batch, m *mesh, first, count uint32) {
	mode := drawDirect
	if b.cameraSlot&cameraLODFlag != 0 {
		b.cameraSlot += first - b.first
		mode = drawCulled
	}
	b.first, b.count = first, count
	r.drawBatch(b, m, mode)
}

// InstanceLevel is an on-demand CPU query. Avoid stalling the GPU to read
// back a draw command that can be reconstructed from the retained inputs.
func (g *cameraLevels) level(r *Renderer, i int) (uint8, bool) {
	if g.active == 0 || r.ctx.Packet == nil || i >= len(r.ctx.Packet.Instances) {
		return 0, false
	}
	in := &r.ctx.Packet.Instances[i]
	mat, found := r.material(in.Material)
	m, ok := r.meshes.Get(meshHandle(in.Mesh))
	if !ok || !found || !r.resident.lodEligible(r, r.ctx.Packet, m, mat) {
		return 0, false
	}
	return g.referenceLevel(r, in, m, i), true
}

func (g *cameraLevels) referenceLevel(r *Renderer, in *gfx.Instance, m *mesh, i int) uint8 {
	d := cameraDeform{stretch: 1}
	if len(g.deformations) != 0 {
		d = g.deformations[i]
	}
	shape := morphed{grow: d.grow, spread: d.spread}
	return r.lod.level(m, mgl32.Vec3(r.spheres[i][:3]), maxScale(in.Transform), shape, d.stretch)
}
