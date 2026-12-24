package render

import (
	"os"
	"testing"

	"github.com/trogonengine/core/contracts/gfx"
	"github.com/trogonengine/render/wgpu"
)

func TestVulkanComputeParity(t *testing.T) { checkComputeParity(t, gfx.BackendVulkan) }
func TestDX12ComputeParity(t *testing.T)   { checkComputeParity(t, gfx.BackendDX12) }
func TestMetalComputeParity(t *testing.T)  { checkComputeParity(t, gfx.BackendMetal) }

func checkComputeParity(t *testing.T, backend gfx.Backend) {
	if testing.Short() || os.Getenv("GOD3_GFX_BACKEND") != string(backend) {
		t.Skipf("select GOD3_GFX_BACKEND=%s for native compute readback", backend)
	}
	t.Run("AutomaticGI", checkAutomaticGI)
	t.Run("GPUEmitters", checkGPUEmitters)
	t.Run("ParticleLighting", checkParticleLighting)
	t.Run("ClusterLists", func(t *testing.T) { checkClusterLists(t, backend) })
	t.Run("RankedLights", func(t *testing.T) { checkRankedLights(t, backend) })
	t.Run("Reference", checkReference)
}

// Each case reports its own adapter. Qualification checks consistency
// across processes and requires physical hardware. Direct test runs can
// still exercise a software Vulkan implementation.
func checkComputeBackend(t *testing.T, caps gfx.Caps) {
	t.Helper()
	t.Log(caps.String())
	want := gfx.Backend(os.Getenv("GOD3_GFX_BACKEND"))
	if !want.DesktopCompute() || caps.Backend != want {
		t.Fatalf("requested %s compute, opened %s", want, caps.Backend)
	}
}

// Observe real device submissions. Keep the concrete device embedded so
// optional features such as timestamps and ray queries remain available.
type parityDevice struct {
	*wgpu.Device
	probes, tree gfx.PipelineID
	dispatches   map[gfx.PipelineID]int
}

func (d *parityDevice) CreateBuffer(desc *gfx.BufferDesc) (gfx.BufferID, error) {
	b := *desc
	if b.Label == "gi.probes" {
		b.Usage |= gfx.BufferCopySrc
	}
	return d.Device.CreateBuffer(&b)
}

func (d *parityDevice) CreateComputePipeline(desc *gfx.ComputePipelineDesc) (gfx.PipelineID, error) {
	id, err := d.Device.CreateComputePipeline(desc)
	switch desc.Label {
	case "dynamicgi.probes":
		d.probes = id
	case "dynamicgi.tileBounds":
		d.tree = id
	}
	return id, err
}

func (d *parityDevice) Submit(list *gfx.CommandList) (gfx.SubmissionIndex, error) {
	index, err := d.Device.Submit(list)
	if err != nil {
		return index, err
	}
	var pipe gfx.PipelineID
	for _, op := range list.Cmds {
		switch op.Op {
		case gfx.OpSetPipeline:
			pipe = gfx.PipelineID(op.ID)
		case gfx.OpDispatch, gfx.OpDispatchIndirect:
			d.dispatches[pipe]++
		}
	}
	return index, nil
}

func newParityStage(t *testing.T, w, h int, cfg Config) (*stage, *parityDevice) {
	t.Helper()
	dev, err := wgpu.Open(wgpu.Config{Backend: gfx.Backend(os.Getenv("GOD3_GFX_BACKEND")), NoFallback: true})
	if err != nil {
		t.Fatal(err)
	}
	d := &parityDevice{Device: dev, dispatches: make(map[gfx.PipelineID]int)}
	s := newStageOnDevice(t, d, w, h, cfg)
	checkComputeBackend(t, d.Caps())
	return s, d
}
