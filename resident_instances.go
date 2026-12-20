package render

import (
	"github.com/go-gl/mathgl/mgl32"
	"github.com/trogonengine/core/contracts/gfx"
)

// GPUInstanceStats describes camera work before GPU rejection. Reused counts
// instances retained across view and lighting changes. ReusedViews counts
// views that skipped either visibility compute or the entire submission.
type GPUInstanceStats struct {
	Batches, Candidates, Reused, Dispatches, ReusedViews uint32
}

// GPUInstanceStats reports camera work on the most recent render call.
func (r *Renderer) GPUInstanceStats() GPUInstanceStats { return r.resident.stats }

type residentInstances struct {
	storage, keepAll, visible, shadows bool
	revision, world                    uint64
	count                              int
	morphs                             gfx.MorphStats
	vp                                 mgl32.Mat4
	stream                             gpuCasterStream
	stats                              GPUInstanceStats
}

func (s *residentInstances) invalidate() { s.revision = 0; s.visible = false }
func (s *residentInstances) supported(r *Renderer, size uint64) bool {
	return r.cfg.GPUInstances && !r.cfg.NoInstanceCulling && !s.stream.failed &&
		r.dev.Caps().Backend != gfx.BackendSoftware && r.limits.MaxStorageBuffersPerShaderStage >= 5 &&
		size <= r.cullLimit() && r.checkWorkgroup("camera culling", casterLanes, 1) == nil
}

func (s *residentInstances) begin(r *Renderer, p *gfx.FramePacket, revision uint64) bool {
	s.stats = GPUInstanceStats{}
	// A future camera can see objects that are behind this one. Only retain
	// the unfiltered input if either visibility or staging can reuse it.
	persistent := revision != 0 && len(p.Billboards) == 0
	gpu := len(p.Instances) >= gpuCasterMinBatch && len(p.Decals) == 0 && s.supported(r, uint64(len(p.Instances))*instanceStride)
	s.keepAll = r.builtins && !r.temporal() && (persistent || gpu)
	if s.keepAll && revision != 0 && revision == s.revision &&
		p.Revision == s.world && s.count == len(p.Instances) && s.shadows == r.hasShadowLights(p) {
		r.stats.Morphs = s.morphs
		r.stats.PoseSamples = len(p.Palettes)
		r.morphs.uploads.count = 0
		s.stats.Reused = uint32(s.count)
		return true
	}
	s.revision = 0
	return false
}

func (s *residentInstances) remember(r *Renderer, p *gfx.FramePacket, revision uint64) {
	if !s.keepAll || revision == 0 || r.temporal() || len(p.Billboards) != 0 || len(p.Instances) != len(r.order) {
		return
	}
	for _, b := range r.batches {
		_, m, ok := r.batchObjects(b)
		if !ok || m.dynamic || len(m.levels) != 0 {
			return
		}
	}
	s.revision, s.world, s.count = revision, p.Revision, len(p.Instances)
	s.shadows, s.morphs = r.hasShadowLights(p), r.stats.Morphs
}

func cameraCandidate(b *batch, mat *material, m *mesh) bool {
	return !b.shadowOnly && !b.fading && b.job < 0 && !mat.blend && !m.dynamic &&
		mat.lit.Shader == LitShader && mat.wind == (gfx.WindBend{})
}

// The packed sphere uses maximum column length. Shear can stretch by
// another sqrt(3) per transform, including the skinning transform.
func cameraRadius(radius float32, model *mgl32.Mat4, m *mesh) float32 {
	if m.joints != 0 {
		return 3 * radius
	}
	x, y, z := model.Col(0).Vec3(), model.Col(1).Vec3(), model.Col(2).Vec3()
	if x.Dot(y) != 0 || y.Dot(z) != 0 || x.Dot(z) != 0 {
		return 1.733 * radius
	}
	return radius
}

func (s *residentInstances) prepare(r *Renderer, p *gfx.FramePacket, reuse bool) error {
	g := &s.stream
	if !reuse {
		g.enabled = s.storage && !g.failed && r.cfg.GPUInstances && !r.cfg.NoInstanceCulling
		if err := g.prepare(r, p, r.batches, len(p.Decals) == 0 && !r.temporal()); err != nil {
			return err
		}
	}
	s.stats.Batches, s.stats.Candidates = g.stats.Batches, g.stats.Candidates
	return nil
}

func (s *residentInstances) indirect(b batch) bool {
	return b.cameraSlot != 0 && b.extraParts == 0 && s.stream.active != 0
}

func (s *residentInstances) dispatch(r *Renderer, t *viewTargets) {
	g := &s.stream
	if g.active == 0 {
		return
	}
	if s.visible && r.frame.ViewProj == s.vp {
		s.stats.ReusedViews++
		return
	}
	if t.instanceGroup == 0 {
		entries := casterComputeBindings{CasterView: t.uniform, CasterBlocks: g.blocks, CasterBounds: g.bounds, CasterSource: r.instBuf, CasterOutput: g.out, CasterArgs: g.args}
		group, err := r.dev.CreateBindGroup(&gfx.BindGroupDesc{Label: "camera.compute", Layout: g.layout, Entries: entries.entries()})
		if err != nil {
			g.disable(r, err)
			s.visible = false
			return
		}
		t.instanceGroup = group
	}
	c := &r.cmds
	for _, pipe := range []gfx.PipelineID{g.reset, g.compact} {
		c.BeginCompute()
		c.SetPipeline(pipe)
		c.SetBindGroup(0, t.instanceGroup)
		c.Dispatch(g.active, 1, 1)
		c.EndPass()
		s.stats.Dispatches++
	}
	s.vp, s.visible = r.frame.ViewProj, true
}

func (t *viewTargets) freeInstanceGroup(r *Renderer) {
	r.Defer(t.instanceGroup.Resource())
	t.instanceGroup = 0
}
func (s *residentInstances) releaseBuffers(r *Renderer) { s.invalidate(); s.stream.releaseBuffers(r) }
func (s *residentInstances) free(r *Renderer)           { s.stream.free(r) }
