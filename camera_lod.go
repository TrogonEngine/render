package render

import (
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

type cameraLevels struct {
	layout                   gfx.BindGroupLayoutID
	pipeline                 gfx.PipelineID
	group                    gfx.BindGroupID
	input, args              gfx.BufferID
	capacity, used           int
	staging, mirror          []byte
	requested, failed, dirty bool
	active, batches          uint32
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
	if g.args, err = r.dev.CreateBuffer(&gfx.BufferDesc{Label: "camera.lod.args", Size: uint64(n) * casterDrawBytes, Usage: gfx.BufferStorage | gfx.BufferIndirect | gfx.BufferCopySrc, Tag: gfx.MemInstance}); err != nil {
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
// meshes keep the existing path, including skinned error bounds, meshlet
// history and stable levels shared with shadows, decals and motion records.
func (s *residentInstances) gpuLOD(r *Renderer, p *gfx.FramePacket, m *mesh, mat *material, found bool, in *gfx.Instance) bool {
	g := &s.levels
	if !found || !s.lodEligible(r, p, m, mat) || g.failed {
		return false
	}
	if g.requested {
		return true
	}
	f := r.dev.Caps().Features
	if !f.Has(gfx.FeatureIndirectFirstInstance) || !f.Has(gfx.FeatureMultiDrawIndirect) {
		return false
	}
	n := len(p.Instances)
	size := uint64(cameraLODHeader) + uint64(n)*32 + uint64(min(n, r.meshes.Len()))*(1+gfx.MaxMeshLODs)*16
	if size > r.cullLimit() || size > uint64(^uint(0)>>1) || (uint64(n)+casterLanes-1)/casterLanes > r.limits.MaxComputeWorkgroupsPerDimension {
		return false
	}
	if err := g.ensure(r, n, int(size)); err != nil {
		g.free(r)
		g.failed = true
		r.log.Warn("render: using CPU level selection", "err", err)
		return false
	}
	g.requested = true
	return true
}

func (s *residentInstances) lodEligible(r *Renderer, p *gfx.FramePacket, m *mesh, mat *material) bool {
	if !s.allowLOD || len(m.levels) < 2 || m.dynamic || m.joints != 0 || m.morphs != nil || mat.blend || mat.lit.Shader != LitShader || (s.shadowLights && !mat.noCast) {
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
	if !reuse {
		g.active, g.batches = 0, 0
		// Draw order is mesh-major. Materials of one mesh share its level table.
		table := cameraLODHeader + len(p.Instances)*32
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
			b.cameraSlot = cameraLODFlag | g.active
			g.batches++
			for j := range b.count {
				idx := r.order[b.first+j]
				model := &p.Instances[idx].Transform
				scale := maxScale(*model)
				sphere := r.spheres[idx]
				sphere[3] = cameraRadius(sphere[3], model, m)
				out := g.staging[cameraLODHeader+int(g.active)*32:]
				putFloats(out, sphere[:])
				putF32(out[16:], scale)
				putF32(out[20:], scale*m.radius)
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

func (g *cameraLevels) draw(r *Renderer, b batch, m *mesh) {
	c := &r.cmds
	c.SetVertexBuffer(1, r.instBuf, 0)
	c.SetIndexBuffer(m.ibuf, gfx.IndexUint32, 0)
	c.MultiDrawIndexedIndirect(g.args, uint64(b.cameraSlot&^cameraLODFlag)*casterDrawBytes, b.count)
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
	return r.lod.level(m, mgl32.Vec3(r.spheres[i][:3]), maxScale(in.Transform), morphed{}, 1), true
}
