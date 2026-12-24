package dynamicgi

import (
	"encoding/binary"
	"math"
	"os"
	"slices"
	"testing"

	"github.com/go-gl/mathgl/mgl32"
	"github.com/trogonengine/core/contracts/gfx"
	"github.com/trogonengine/render/wgpu"
)

// The 12,288 triangles in this grid span many workgroups. Moving the red
// emitter from above the probes to enclose them requires updating bounds
// all the way up the tree. A stale or missing subtree changes the SH.
func TestVulkanLargeProbeTree(t *testing.T) {
	p, src, middle := cubeGrid(false)
	src.Materials[2].Params.Emissive = vec{0, .2, 0}
	src.Materials[3] = &gfx.MaterialDesc{Params: gfx.MaterialParams{Emissive: vec{1, 0, 0}}}
	p.Instances[middle].Material = 3
	p.Instances[middle].Transform = mgl32.Translate3D(0, 4, 0)

	cpu, gpu := sceneForTest(t, 1), sceneForTest(t, 1)
	budget := len(cpu.Volume().SH)
	dev, out := probeTreeTarget(t, gpu)

	check := func(stage string, reset, dispatch bool) vec {
		t.Helper()
		if left, err := cpu.Update(&p, src, budget); err != nil || left != 0 {
			t.Fatalf("%s CPU: pending=%d error=%v", stage, left, err)
		}
		if reset {
			if err := dev.WriteBuffer(out, 0, make([]byte, 48*budget)); err != nil {
				t.Fatal(err)
			}
		}
		left, fence, err := gpu.Compute(dev, out, &p, src, budget, reset)
		if err != nil || left != 0 || (fence != 0) != dispatch {
			t.Fatalf("%s GPU: pending=%d fence=%d want dispatch=%t error=%v", stage, left, fence, dispatch, err)
		}
		if len(gpu.world.nodes) != 0 || (len(cpu.world.nodes) != 0) != (len(p.Instances) != 0) {
			t.Fatalf("%s: unexpected host BVH sizes for CPU %d GPU %d", stage, len(cpu.world.nodes), len(gpu.world.nodes))
		}
		checkProbeTreeSH(t, stage, dev, out, cpu.Volume().SH)
		return cpu.Volume().SH[0][0]
	}

	above := check("initial build", false, true)
	check("converged", false, false)
	p.Instances[middle].Transform = mgl32.Ident4()
	red := check("moved emitter", false, true)
	src.Materials[3].Params.Emissive = vec{0, 0, 1}
	blue := check("material edit", false, true)

	// The additional cube changes the tree size and puts an emitter at
	// the end of the input, where a partial workgroup must still process it.
	inner := p.Instances[middle]
	inner.Material = 2
	inner.Transform = mgl32.Scale3D(.5, .5, .5)
	p.Instances = append(p.Instances, inner)
	green := check("added inner cube", false, true)
	all := p.Instances
	p.Instances = nil
	empty := check("empty", false, true)
	p.Instances = all
	check("restored", false, true)
	check("overwritten target", true, true)
	check("converged after reset", false, false)

	// Move more than one workgroup of triangle references, including
	// both emitters enclosing the probes. Exercise a dense refit and
	// then the periodic sort without changing the size of the tree.
	for i := range p.Instances {
		p.Instances[i].Transform[13] = 4
	}
	away := check("dense movement", false, true)
	gpu.gpu.builder.refits = maxRefits
	p.Instances[middle].Transform[13] = 0
	back := check("periodic sort", false, true)
	if away[2] >= .5 || back[2] <= 3 {
		t.Fatalf("dense movement %v, sorted %v", away, back)
	}
	if !(above[0] < .5 && above[1] > 0 && red[0] > 3 && blue[2] > 3 && green[1] > .6 && empty == (vec{})) {
		t.Fatalf("unexpected irradiance above %v red %v blue %v green %v empty %v", above, red, blue, green, empty)
	}
}

// Changing the tracing backend invalidates tree layout even when the
// packet and its source identities remain unchanged.
func TestVulkanProbeTreeBackendSwitch(t *testing.T) {
	s := sceneForTest(t, 2)
	dev, out := probeTreeTarget(t, s)
	p, src, _ := cubeGrid(false)
	budget := len(s.Volume().SH)
	update := func() {
		t.Helper()
		if left, err := s.Update(&p, src, budget); err != nil || left != 0 || len(s.world.nodes) == 0 {
			t.Fatalf("CPU: pending=%d nodes=%d error=%v", left, len(s.world.nodes), err)
		}
	}
	update()
	before := s.Volume()
	want := slices.Clone(before.SH)
	if want[0][0][0] < 3 {
		t.Fatal("expected nonzero room lighting", want[0])
	}
	left, fence, err := s.Compute(dev, out, &p, src, budget, false)
	if err != nil || left != 0 || fence == 0 || len(s.world.nodes) != 0 {
		t.Fatalf("GPU: pending=%d fence=%d host nodes=%d error=%v", left, fence, len(s.world.nodes), err)
	}
	checkProbeTreeSH(t, "CPU to GPU", dev, out, want)
	if err := s.Close(); err != nil {
		t.Fatal(err)
	}
	update()
	if s.Volume() == before || !slices.Equal(s.Volume().SH, want) {
		t.Fatal("failed to republish matching CPU probe coefficients after GPU close")
	}
}

func probeTreeTarget(t testing.TB, gpu *Scene) (*wgpu.Device, gfx.BufferID) {
	t.Helper()
	return probeTreeTargetOn(t, gpu, gfx.BackendVulkan)
}

func probeTreeTargetOn(t testing.TB, gpu *Scene, backend gfx.Backend) (*wgpu.Device, gfx.BufferID) {
	t.Helper()
	if os.Getenv("GOD3_GFX_BACKEND") != string(backend) {
		t.Skipf("set GOD3_GFX_BACKEND=%s", backend)
	}
	dev, err := wgpu.Open(wgpu.Config{Backend: backend, NoFallback: true})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := dev.Close(); err != nil {
			t.Error(err)
		}
	})
	caps := dev.Caps()
	t.Log(caps.String())
	if caps.Backend != backend {
		t.Fatalf("requested %s, got %s", backend, caps.Backend)
	}
	size := 48 * len(gpu.Volume().SH)
	out, err := dev.CreateBuffer(&gfx.BufferDesc{Size: uint64(size), Usage: gfx.BufferStorage | gfx.BufferCopySrc | gfx.BufferCopyDst})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := dev.Release(out.Resource()); err != nil {
			t.Error(err)
		}
	})
	t.Cleanup(func() {
		if err := gpu.Close(); err != nil {
			t.Error(err)
		}
	})

	return dev, out
}

func checkProbeTreeSH(t *testing.T, stage string, dev *wgpu.Device, out gfx.BufferID, expected []coefficients) {
	t.Helper()
	data := make([]byte, 48*len(expected))
	if err := dev.ReadBuffer(out, 0, data); err != nil {
		t.Fatal(stage, err)
	}
	for i, sh := range expected {
		for k, row := range sh {
			for ch, want := range row {
				got := math.Float32frombits(binary.LittleEndian.Uint32(data[4*(12*i+4*ch+k):]))
				if !finite(got) || math.Abs(float64(got-want)) > .001 {
					t.Fatalf("%s: probe %d channel %d coefficient %d: GPU %g CPU %g", stage, i, ch, k, got, want)
				}
			}
		}
	}
}

// Measure the complete update, including packet preparation and a queue
// fence. The buffers and pipelines stay warm in both paths. Removing the
// cached instance list forces reconstruction without reallocating buffers.
func BenchmarkVulkanProbeTree(b *testing.B) {
	for _, mode := range []string{"Host", "Device"} {
		for _, edit := range []string{"Build", "Move"} {
			b.Run(mode+"/"+edit, func(b *testing.B) {
				p, src, middle := cubeGrid(false)
				s, err := NewScene(gfx.IrradianceVolume{Res: [3]int{1, 1, 1}}, 8, 1)
				if err != nil {
					b.Fatal(err)
				}
				dev, out := probeTreeTarget(b, s)
				var d gfx.Device = dev
				if mode == "Host" {
					d = &limitedTreeDevice{dev}
				}
				step := func() {
					pos := &p.Instances[middle].Transform[13]
					*pos = .25 - *pos
					if edit == "Build" {
						s.parts = nil
					}
					_, idx, err := s.Compute(d, out, &p, src, 1, false)
					if err != nil || idx == 0 {
						b.Fatal(idx, err)
					}
					if err := dev.Wait(idx); err != nil {
						b.Fatal(err)
					}
				}
				step()
				step()
				if (s.gpu.builder != nil) != (mode == "Device") {
					b.Fatal("wrong tree backend")
				}
				b.ReportAllocs()
				for b.Loop() {
					step()
				}
			})
		}
	}
}
