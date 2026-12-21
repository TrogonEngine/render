package render

import (
	"errors"
	"math/bits"

	"github.com/go-gl/mathgl/mgl32"
	"github.com/trogonengine/core/contracts/gfx"
)

// GPUClusterStats reports camera views binned on the GPU during the last
// frame. Reused views already had matching light lists on the device.
type GPUClusterStats struct {
	Dispatched, Reused int
	Ranked             int // candidates ranked in compute, before the view light budget
}

// GPUClusterStats returns the last frame's dispatch and reuse counts.
func (r *Renderer) GPUClusterStats() GPUClusterStats { return r.clusterCompute.stats }

const gpuClusterThreshold = 64

func (lb *lightBuffers) clusterGroups() uint32 {
	return uint32(clusterCount * lb.words / 64)
}

type clusterPipeline struct {
	rankLayout gfx.BindGroupLayoutID
	rankPipe   gfx.PipelineID
	layout     gfx.BindGroupLayoutID
	pipe       gfx.PipelineID
	failed     bool
	stats      GPUClusterStats
}

type viewClusterGPU struct {
	rank               lightRanking
	boxes, lights      gfx.BufferID
	group              gfx.BindGroupID
	boxData, lightData []byte
	residentLights     []byte
	projection         mgl32.Mat4
	valid              bool
}

func (g *viewClusterGPU) free(r *Renderer) {
	g.rank.free(r)
	r.Defer(g.group.Resource())
	r.Defer(g.lights.Resource())
	r.Defer(g.boxes.Resource())
}

func (s *clusterPipeline) free(r *Renderer) {
	r.Defer(s.rankPipe.Resource())
	r.Defer(s.rankLayout.Resource())
	r.Defer(s.pipe.Resource())
	r.Defer(s.layout.Resource())
	*s = clusterPipeline{}
}

func (lb *lightBuffers) clusterSupported(r *Renderer) bool {
	return r.cfg.GPUClusters && !r.clusterCompute.failed && r.dev.Caps().Backend == gfx.BackendVulkan &&
		r.limits.MaxStorageBuffersPerShaderStage >= 4 && r.cullLimit() >= clusterCount*gpuClusterBoxSize &&
		r.limits.MaxComputeWorkgroupsPerDimension >= uint64(lb.clusterGroups()) && r.limits.MaxComputeWorkgroupStorageSize >= 256 &&
		r.checkWorkgroup("light clusters", 64, 1) == nil
}

// Both paths write the same masks. Failed compute setup leaves the CPU
// buffers ready for use without rebuilding the lit bind group.
func (lb *lightBuffers) enableGPU(r *Renderer) error {
	if !lb.clusterSupported(r) {
		return nil
	}
	s := &r.clusterCompute
	if s.pipe == 0 {
		desc := layoutClusterCompute()
		var err error
		s.layout, err = r.dev.CreateBindGroupLayout(&desc)
		if err == nil {
			err = r.computePipelines("cluster_compute.wgsl", "trogon.cluster", []gfx.BindGroupLayoutID{s.layout}, map[string]*gfx.PipelineID{"cs_clusters": &s.pipe})
		}
		if err != nil {
			s.free(r)
			s.failed = true
			if errors.Is(err, gfx.ErrDeviceLost) {
				return err
			}
			r.log.Warn("render: using CPU light clusters", "err", err)
			return nil
		}
	}
	g := new(viewClusterGPU)
	fail := func(err error) error {
		g.free(r)
		if errors.Is(err, gfx.ErrDeviceLost) {
			return err
		}
		r.log.Warn("render: using CPU light clusters for view", "err", err)
		return nil
	}
	for _, buf := range []struct {
		dst  *gfx.BufferID
		name string
		size uint64
	}{
		{&g.boxes, "cluster.boxes", clusterCount * gpuClusterBoxSize},
		{&g.lights, "cluster.lights", uint64(r.cfg.LocalLights) * gpuClusterLightSize},
	} {
		id, err := r.dev.CreateBuffer(&gfx.BufferDesc{Label: buf.name, Size: buf.size, Usage: gfx.BufferStorage | gfx.BufferCopyDst, Tag: gfx.MemUniform})
		if err != nil {
			return fail(err)
		}
		*buf.dst = id
	}
	bindings := clusterComputeBindings{CellBoxes: g.boxes, CellLights: g.lights, CellRanges: lb.clusters, CellIndices: lb.indices}
	group, err := r.dev.CreateBindGroup(&gfx.BindGroupDesc{Label: "cluster.compute", Layout: s.layout, Entries: bindings.entries()})
	if err != nil {
		return fail(err)
	}
	g.group = group
	g.boxData = make([]byte, clusterCount*gpuClusterBoxSize)
	g.lightData = make([]byte, r.cfg.LocalLights*gpuClusterLightSize)
	lb.gpu = g
	return nil
}

// A change of backend invalidates both the uploaded list and the CPU
// intersection cache. Probe captures and small scenes keep CPU binning.
func (lb *lightBuffers) selectGPU(count int) {
	enabled := lb.gpu != nil && lb.bounded && count >= gpuClusterThreshold
	if enabled == lb.onGPU {
		return
	}
	// Compute writes both CPU output buffers directly.
	lb.residentIndices = lb.residentIndices[:0]
	lb.residentClusters = lb.residentClusters[:0]
	lb.onGPU = enabled
	lb.dirty = true
	for i := range lb.bins {
		lb.bins[i].valid = false
	}
}

func (lb *lightBuffers) dispatch(r *Renderer) error {
	if !lb.onGPU {
		return nil
	}
	g, s := lb.gpu, &r.clusterCompute
	n := lb.len()
	if g.rank.active {
		n = g.rank.selected
		if g.valid && g.rank.unchanged {
			s.stats.Reused++
			return nil
		}
	} else if g.valid && !lb.dirty && lb.filled == n {
		s.stats.Reused++
		return nil
	}
	if g.projection != lb.proj {
		for i, b := range lb.bounds {
			radius := b.radius
			if b.unbounded {
				radius = -1
			}
			box := gpuClusterBox{Low: b.lo.Vec4(0), High: b.hi.Vec4(0), Sphere: b.center.Vec4(radius)}
			box.Encode(g.boxData[i*gpuClusterBoxSize:])
		}
		if err := r.dev.WriteBuffer(g.boxes, 0, g.boxData); err != nil {
			return err
		}
		g.projection = lb.proj
	}
	if g.rank.active {
		if err := g.rank.dispatch(r, lb); err != nil {
			return err
		}
	} else {
		// The first record also holds the grid dimensions and active light count.
		// A zero count clears every cell after all lights leave the frustum.
		for i := range max(n, 1) {
			var light gpuClusterLight
			if i < n {
				b := &lb.bins[i]
				v, q := &b.reach, b.span
				light.PositionRange = v.pos.Vec4(v.reach)
				light.DirectionSin = v.dir.Vec4(v.sin)
				light.Cone[0] = v.cos
				if v.spot {
					light.Cone[1] = 1
				}
				light.SpanMin = [4]uint32{uint32(q.x0), uint32(q.y0), uint32(q.z0)}
				light.SpanMax = [4]uint32{uint32(q.x1), uint32(q.y1), uint32(q.z1)}
			}
			if i == 0 {
				light.SpanMin[3] = clusterTilesX
				light.SpanMax[3] = clusterTilesY
				light.Cone[2] = float32(n)
				light.Cone[3] = float32(bits.TrailingZeros(uint(lb.words)))
			}
			light.Encode(g.lightData[i*gpuClusterLightSize:])
		}
		if err := writeResidentRecords(r.dev, g.lights, &g.residentLights, g.lightData[:max(1, n)*gpuClusterLightSize], gpuClusterLightSize); err != nil {
			return err
		}
	}
	r.cmds.BeginCompute()
	r.cmds.SetPipeline(s.pipe)
	r.cmds.SetBindGroup(0, g.group)
	if g.rank.active {
		r.cmds.DispatchIndirect(g.rank.history, 4*rankCapacity)
	} else {
		r.cmds.Dispatch(lb.clusterGroups(), 1, 1)
	}
	r.cmds.EndPass()
	g.valid = true
	lb.dirty = false
	lb.filled = n
	s.stats.Dispatched++
	return nil
}
