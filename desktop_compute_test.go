package render

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/go-gl/mathgl/mgl32"
	"github.com/trogonengine/core/contracts/gfx"
	"github.com/trogonengine/render/null"
)

// This records renderer commands, not shader results. The native parity
// tests exercise the same paths with readback on the selected adapter.
type computeRecorder struct {
	*null.Device
	backend          gfx.Backend
	dispatches       map[string]int
	indirectClusters int
	reads            int
}

func (d *computeRecorder) Caps() gfx.Caps {
	c := d.Device.Caps()
	c.Backend = d.backend
	return c
}

func (d *computeRecorder) Submit(l *gfx.CommandList) (gfx.SubmissionIndex, error) {
	var pipeline gfx.PipelineID
	for _, op := range l.Cmds {
		switch op.Op {
		case gfx.OpSetPipeline:
			pipeline = gfx.PipelineID(op.ID)
		case gfx.OpDispatch, gfx.OpDispatchIndirect:
			name := d.Label(pipeline.Resource())
			d.dispatches[name]++
			if op.Op == gfx.OpDispatchIndirect && name == "trogon.cluster.cs_clusters" {
				d.indirectClusters++
			}
		}
	}
	return d.Device.Submit(l)
}

func (d *computeRecorder) ReadBuffer(id gfx.BufferID, offset uint64, dst []byte) error {
	if d.Label(id.Resource()) != "reference" || offset != 32 || offset+uint64(len(dst)) > d.Bytes(id.Resource()) {
		return gfx.ErrUnsupported
	}
	d.reads++
	clear(dst)
	return nil
}

func TestDesktopComputeCommands(t *testing.T) {
	for _, backend := range []gfx.Backend{gfx.BackendVulkan, gfx.BackendDX12, gfx.BackendMetal} {
		t.Run(string(backend), func(t *testing.T) {
			d := &computeRecorder{Device: null.New(null.Config{}), backend: backend, dispatches: make(map[string]int)}
			r, err := New(d, Config{GPUClusters: true, DynamicGI: GIConfig{Enabled: true, Rays: 8, ProbeBudget: 1}, NoBackgroundPrewarm: true, ShadowSize: 64, ProbeSize: 16})
			if err != nil {
				t.Fatal(err)
			}
			defer closeAll(t, r, d.Device)
			if err := r.PrewarmBuiltins(); err != nil {
				t.Fatal(err)
			}
			mesh, err := r.CreateMesh(cube())
			if err != nil {
				t.Fatal(err)
			}
			p := packet([]gfx.MeshID{mesh}, 1)
			p.Instances[0].Transform = mgl32.Translate3D(0, 0, -3)
			p.Lights = clusterPacketForBudget(gpuClusterThreshold).Lights
			p.GPUEmitters = []gfx.GPUEmitter{{Count: 1, Lifetime: 60}}
			if err := r.Render(p); err != nil {
				t.Fatal(err)
			}
			if _, active := r.GIProgress(); !active || r.GPUClusterStats().Dispatched != 1 {
				t.Fatal("inactive probe or cluster pass")
			}
			for _, label := range []string{"dynamicgi.probes", "dynamicgi.tileBounds", "trogon.cluster.cs_clusters", "effects.simulation.cs_effects"} {
				if d.dispatches[label] != 1 {
					t.Fatalf("expected one %s dispatch, got %v", label, d.dispatches)
				}
			}
			if d.indirectClusters != 0 {
				t.Fatal("unexpected indirect clustering below the ranking threshold")
			}
			p.Frame++
			p.Lights = clusterPacketForBudget(MaxLights + 1).Lights
			if err := r.Render(p); err != nil {
				t.Fatal(err)
			}
			if d.dispatches["cluster.rank.cs_rank"] != 1 || d.indirectClusters != 1 {
				t.Fatalf("expected ranking and indirect clustering, got %v and %d indirect dispatches", d.dispatches, d.indirectClusters)
			}
			ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
			defer cancel()
			if _, err := r.TraceReference(ctx, p, ReferenceSettings{Samples: 1, Bounces: 1}); err != nil {
				t.Fatal(err)
			}
			if d.dispatches["reference"] != 1 || d.reads != 1 {
				t.Fatal("missing reference dispatch or readback", d.dispatches, d.reads)
			}
		})
	}
}

func TestDesktopComputeLimits(t *testing.T) {
	for _, backend := range []gfx.Backend{gfx.BackendNull, gfx.BackendSoftware, gfx.BackendGLES, gfx.BackendMetal, gfx.BackendDX12} {
		t.Run(string(backend), func(t *testing.T) {
			limits := gfx.BaselineLimits()
			if backend == gfx.BackendMetal || backend == gfx.BackendDX12 {
				limits.MaxStorageBuffersPerShaderStage = 2
			}
			d := &computeRecorder{Device: null.New(null.Config{Limits: limits}), backend: backend, dispatches: make(map[string]int)}
			r, err := New(d, Config{GPUClusters: true, DynamicGI: GIConfig{Enabled: true}, NoBackgroundPrewarm: true, Logger: quietLogger()})
			if err != nil {
				t.Fatal(err)
			}
			defer closeAll(t, r, d.Device)
			mesh, err := r.CreateMesh(cube())
			if err != nil {
				t.Fatal(err)
			}
			p := packet([]gfx.MeshID{mesh}, 1)
			p.Lights = clusterPacketForBudget(gpuClusterThreshold).Lights
			if err := r.Render(p); err != nil {
				t.Fatal(err)
			}
			if _, active := r.GIProgress(); active || r.views[0].lb.gpu != nil {
				t.Fatal("expected packet lighting and CPU clusters")
			}
			if _, err := r.TraceReference(t.Context(), p, ReferenceSettings{Samples: 1, Bounces: 1}); !errors.Is(err, gfx.ErrUnsupported) {
				t.Fatal("trace", err)
			}
			if err := r.views[0].effects.ensure(r, 1); !errors.Is(err, gfx.ErrUnsupported) {
				t.Fatal("particles", err)
			}
		})
	}
}
