package render

import (
	"github.com/go-gl/mathgl/mgl32"
	"github.com/trogonengine/core/contracts/gfx"
)

const adaptiveInstanceThreshold = 1024

// GPUInstanceStats describes camera work before GPU rejection. Reused counts
// instances retained across view and lighting changes. ReusedViews counts
// views that skipped either visibility compute or the entire submission.
type GPUInstanceStats struct {
	Batches, Candidates, Reused, Dispatches, ReusedViews uint32
}

// GPUInstanceStats reports camera work on the most recent render call.
func (r *Renderer) GPUInstanceStats() GPUInstanceStats { return r.resident.stats }

type residentInstances struct {
	storage, keepAll, visible, shadows  bool
	revision, world                     uint64
	count                               int
	morphs                              gfx.MorphStats
	vp                                  mgl32.Mat4
	stream                              gpuCasterStream
	levels                              cameraLevels
	mixed                               mixedTransparency
	sortPipe, mergePipe                 gfx.PipelineID
	sortCount, sortBlock                uint32
	sortFailed, sortActive, sortAllowed bool
	sortView                            mgl32.Mat4
	allowLOD, shadowLights, direct      bool
	stats                               GPUInstanceStats
}

func (s *residentInstances) invalidate() { s.revision = 0; s.visible = false }
func (s *residentInstances) supported(r *Renderer, size uint64) bool {
	backend := r.dev.Caps().Backend
	if !r.cfg.GPUInstances && !(r.cfg.AdaptiveInstances && backend.DesktopCompute()) {
		return false
	}
	// The camera pass binds one frame uniform and five storage buffers.
	// cs_reset writes a zero firstInstance and draws bind their batch base.
	return backend != gfx.BackendSoftware && !r.cfg.NoInstanceCulling && !s.stream.failed &&
		r.limits.MaxStorageBuffersPerShaderStage >= 5 && r.limits.MaxBindingsPerBindGroup >= 6 &&
		r.limits.MaxUniformBuffersPerShaderStage >= 1 && r.limits.MaxComputeWorkgroupsPerDimension > 0 &&
		size <= r.cullLimit() && size/4 <= 1<<32 && r.checkWorkgroup("camera culling", casterLanes, 1) == nil
}

func (s *residentInstances) begin(r *Renderer, p *gfx.FramePacket, revision uint64) bool {
	s.stats = GPUInstanceStats{}
	// A future camera can see objects that are behind this one. Only retain
	// the unfiltered input if either visibility or staging can reuse it.
	persistent := revision != 0 && (len(p.Billboards) == 0 || r.scenes.source != nil)
	gpu := (r.cfg.GPUInstances || len(p.Instances) >= adaptiveInstanceThreshold) && s.supported(r, uint64(len(p.Instances))*instanceStride)
	s.keepAll = r.builtins && (persistent || gpu && len(p.Instances) >= gpuCasterMinBatch)
	s.allowLOD = r.builtins && gpu && len(p.Views) > 0 && len(p.Views) <= cameraLODViews
	s.shadowLights = r.hasShadowLights(p)
	if s.keepAll && revision != 0 && revision == s.revision &&
		p.Revision == s.world && (s.count == len(p.Instances) || r.scenes.source != nil && (r.scenes.source.tail != 0 || r.scenes.source.regroup)) && s.shadows == s.shadowLights && (!s.levels.requested || s.allowLOD) {
		r.stats.Morphs = s.morphs
		r.stats.PoseSamples = len(p.Palettes)
		r.morphs.uploads.count = 0
		s.stats.Reused = uint32(s.count)
		return true
	}
	s.revision = 0
	s.levels.requested = false
	return false
}

func (s *residentInstances) remember(r *Renderer, p *gfx.FramePacket, revision uint64) {
	if !s.keepAll || revision == 0 || len(p.Billboards) != 0 && r.scenes.source == nil || len(p.Instances) != len(r.order) {
		return
	}
	for _, b := range r.batches {
		mat, m, ok := r.batchObjects(b)
		if !ok || m.dynamic && m.deformation == nil && r.rt.streams[b.mesh] == nil || len(m.levels) != 0 && (!s.levels.requested || !s.lodEligible(r, p, m, mat)) {
			return
		}
	}
	s.revision, s.world, s.count = revision, p.Revision, len(p.Instances)
	s.shadows, s.morphs = r.hasShadowLights(p), r.stats.Morphs
}

func (s *residentInstances) cameraCandidate(r *Renderer, p *gfx.FramePacket, b *batch, mat *material, m *mesh) bool {
	// The packed sphere includes the material's wind margin. Motion vectors
	// and split decal receivers still draw from the original instance order.
	return !b.shadowOnly && b.job < 0 && (!mat.blend || s.sortAllowed) && (mat.lit.Shader == LitShader || mat.rigid) &&
		!(s.levels.requested && s.lodEligible(r, p, m, mat))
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
		// Shadow culling may have requested storage independently. Check
		// camera capabilities against the actual allocation, including padding.
		g.enabled = s.storage && (r.cfg.GPUInstances || len(r.order) >= adaptiveInstanceThreshold) &&
			s.supported(r, uint64(r.instCap)*instanceStride)
		s.sortActive = false
		s.sortAllowed = g.enabled && !s.sortFailed && r.limits.MaxComputeWorkgroupStorageSize >= 16384 && s.singleBlend(r, p)
		if err := g.prepare(r, p, r.batches, true); err != nil {
			return err
		}
	}
	s.mixed.prepare(r, reuse)
	if err := s.levels.prepare(r, p, reuse); err != nil {
		return err
	}
	s.stats.Batches, s.stats.Candidates = g.stats.Batches+s.levels.batches, g.stats.Candidates+s.levels.active
	return nil
}

func (s *residentInstances) indirect(b batch) bool {
	return b.extraParts == 0 && (b.cameraSlot&cameraLODFlag != 0 || !s.direct && s.sparseCamera(b))
}

func (s *residentInstances) sparseCamera(b batch) bool {
	return b.cameraSlot != 0 && b.cameraSlot&cameraLODFlag == 0 && s.stream.active != 0
}

// Sample one candidate from each of 32 strata. A nearly full view is
// cheaper to draw directly. A wrong prediction changes only the cost.
func (s *residentInstances) dense(r *Renderer, t *viewTargets) bool {
	if r.cfg.GPUInstances || s.sortActive || s.stream.stats.Candidates < adaptiveInstanceThreshold {
		return false
	}
	rejected := 0
	for i := 0; i < 32; i++ {
		j := (2*i + 1) * len(r.order) / 64
		if !t.frustum.contains(r.spheres[r.order[j]]) {
			rejected++
			if rejected >= 4 {
				return false
			}
		}
	}
	return true
}

func (s *residentInstances) dispatch(r *Renderer, t *viewTargets) error {
	g := &s.stream
	s.direct = g.active != 0 && s.dense(r, t)
	if g.active == 0 || s.direct {
		return nil
	}
	if s.visible && r.frame.ViewProj == s.vp && (!s.sortActive || s.sortView == r.frame.View) {
		s.stats.ReusedViews++
		return nil
	}
	if t.instanceGroup == 0 {
		entries := cameraSortComputeBindings{SortFrame: t.uniform, SortBlocks: g.blocks, SortBounds: g.bounds, SortSource: r.instBuf, SortOutput: g.out, SortArgs: g.args}
		group, err := r.dev.CreateBindGroup(&gfx.BindGroupDesc{Label: "camera.compute", Layout: g.layout, Entries: entries.entries()})
		if err != nil {
			g.disable(r, err)
			s.visible = false
			return nil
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
	if s.sortActive {
		s.dispatchSort(r, t.instanceGroup)
		s.sortView = r.frame.View
	}
	s.vp, s.visible = r.frame.ViewProj, true
	return nil
}

func (t *viewTargets) freeInstanceGroup(r *Renderer) {
	r.Defer(t.instanceGroup.Resource())
	t.instanceGroup = 0
}
func (s *residentInstances) releaseBuffers(r *Renderer) {
	s.invalidate()
	s.stream.releaseBuffers(r)
	s.mixed.releaseBuffers(r)
}
func (s *residentInstances) free(r *Renderer) {
	r.Defer(s.sortPipe.Resource())
	r.Defer(s.mergePipe.Resource())
	s.levels.free(r)
	s.mixed.free(r)
	s.stream.free(r)
}
