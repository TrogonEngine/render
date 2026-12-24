package render

import (
	"bytes"
	"encoding/binary"
	"errors"
	"math"
	"os"
	"strconv"
	"strings"
	"testing"

	"github.com/go-gl/mathgl/mgl32"
	"github.com/trogonengine/core/contracts/gfx"
	"github.com/trogonengine/render/null"
	"github.com/trogonengine/render/wgpu"
)

type readableClusterDevice struct {
	gfx.Device
	failAlloc, failSubmit bool
}

func (d *readableClusterDevice) CreateBuffer(desc *gfx.BufferDesc) (gfx.BufferID, error) {
	c := *desc
	if strings.HasSuffix(c.Label, ".clusters") || strings.HasSuffix(c.Label, ".light_index") {
		c.Usage |= gfx.BufferCopySrc
	}
	if d.failAlloc && c.Label == "cluster.lights" {
		return 0, gfx.ErrUnsupported
	}
	return d.Device.CreateBuffer(&c)
}
func (d *readableClusterDevice) Submit(l *gfx.CommandList) (gfx.SubmissionIndex, error) {
	if d.failSubmit {
		return 0, gfx.ErrUnsupported
	}
	return d.Device.Submit(l)
}

func clusterPacketForBudget(budget int) *gfx.FramePacket {
	p := packet(nil, 0)
	p.Views[0].Proj = gfx.PerspectiveReverseZ(1, 16./9, .1)
	for i := range budget {
		p.Lights = append(p.Lights, gfx.Light{Type: gfx.LightType(i % 2), Position: mgl32.Vec3{float32(i%16) - 8, 2, -float32(i/16%16) - 1}, Intensity: 1, Range: 5, Direction: mgl32.Vec3{0, -1, -1}, Color: mgl32.Vec3{1, 1, 1}})
	}
	return p
}

func TestClusterComputeFallback(t *testing.T) {
	r, d := newRenderer(t, null.Config{}, Config{GPUClusters: true})
	defer closeAll(t, r, d)
	if err := r.Render(clusterPacketForBudget(DefaultLocalLights)); err != nil {
		t.Fatal(err)
	}
	if r.GPUClusterStats() != (GPUClusterStats{}) || r.views[0].lb.gpu != nil || len(r.views[0].lb.indexData) == 0 {
		t.Fatal("expected CPU lists on null device")
	}
}

func checkClusterLists(t *testing.T, backend gfx.Backend) {
	dev, err := wgpu.Open(wgpu.Config{Backend: backend, NoFallback: true})
	if err != nil {
		t.Fatal(err)
	}
	defer func() {
		if err := dev.Close(); err != nil {
			t.Error(err)
		}
	}()
	for _, budget := range []int{DefaultLocalLights, 333, 512, MaxLights} {
		t.Run(strconv.Itoa(budget), func(t *testing.T) {
			testClusterBudget(t, dev, budget)
		})
	}
}

func testClusterBudget(t *testing.T, dev *wgpu.Device, budget int) {
	checkComputeBackend(t, dev.Caps())
	observed := &parityDevice{Device: dev, dispatches: make(map[gfx.PipelineID]int)}
	d := &readableClusterDevice{Device: observed}
	r, err := New(d, Config{LocalLights: budget, GPUClusters: true, ShadowSize: 64, ProbeSize: 16, NoBackgroundPrewarm: true})
	if err != nil {
		t.Fatal(err)
	}
	defer func() {
		if err := r.Close(); err != nil {
			t.Error(err)
		}
	}()
	if err := r.PrewarmBuiltins(); err != nil {
		t.Fatal(err)
	}
	p := clusterPacketForBudget(budget)
	headers := make([]byte, clusterCount*8)
	ids := make([]byte, clusterCount*clusterWords(budget)*4)
	draw := func(want GPUClusterStats) {
		t.Helper()
		before := observed.dispatches[r.clusterCompute.pipe]
		if err := r.Render(p); err != nil {
			t.Fatal(err)
		}
		if actual := observed.dispatches[r.clusterCompute.pipe] - before; actual != want.Dispatched {
			t.Fatalf("submitted %d cluster dispatches, want %d", actual, want.Dispatched)
		}
		if stats := r.GPUClusterStats(); stats != want {
			t.Fatal(stats, want)
		}
	}
	check := func(stage string) int {
		t.Helper()
		lb := &r.views[0].lb
		if err := dev.ReadBuffer(lb.clusters, 0, headers); err != nil {
			t.Fatal(err)
		}
		if err := dev.ReadBuffer(lb.indices, 0, ids); err != nil {
			t.Fatal(err)
		}
		total := 0
		for i := range clusterCount {
			start := int(binary.LittleEndian.Uint32(headers[i*8:]))
			words := binary.LittleEndian.Uint32(headers[i*8+4:])
			if start != lb.words*i {
				t.Fatalf("%s: cluster %d starts at word %d", stage, i, start)
			}
			x, y, z := int32(i%clusterTilesX), int32(i/clusterTilesX%clusterTilesY), int32(i/(clusterTilesX*clusterTilesY))
			var want [MaxLights / 32]uint32
			var present uint32
			for j := range lb.len() {
				b := &lb.bins[j]
				s := b.span
				if x < s.x0 || x > s.x1 || y < s.y0 || y > s.y1 || z < s.z0 || z > s.z1 || !scalarClusterHit(b.reach, &lb.bounds[i]) {
					continue
				}
				want[j/32] |= 1 << (j % 32)
				present |= 1 << (j / 32)
				total++
			}
			if words != present {
				t.Fatalf("%s: cluster %d active words %08b want %08b", stage, i, words, present)
			}
			for j, mask := range want[:lb.words] {
				if got := binary.LittleEndian.Uint32(ids[(start+j)*4:]); got != mask {
					t.Fatalf("%s: cluster %d word %d got %08x want %08x", stage, i, j, got, mask)
				}
			}
		}
		return total
	}
	fresh := GPUClusterStats{Dispatched: 1}
	cached := GPUClusterStats{Reused: 1}
	draw(fresh)
	if check("mixed") == 0 {
		t.Fatal("no lights")
	}
	draw(cached)
	p.Views[0].View = mgl32.Translate3D(.13, 0, 0)
	d.failSubmit = true
	if err := r.Render(p); !errors.Is(err, gfx.ErrUnsupported) {
		t.Fatal(err)
	}
	d.failSubmit = false
	draw(fresh)
	check("retry")
	p.Views[0].Proj = gfx.PerspectiveReverseZ(.8, 1, .5)
	draw(fresh)
	check("resize")
	lights := p.Lights
	p.Lights = p.Lights[120:122]
	draw(GPUClusterStats{})
	if len(r.views[0].lb.indexData) == 0 {
		t.Fatal("missing CPU list")
	}
	p.Lights = lights
	for i := range lights {
		lights[i].Position = mgl32.Vec3{0, 0, -2}
		lights[i].Type = gfx.LightPoint
		lights[i].Range = 400
	}
	draw(fresh)
	if check("dense") <= 64<<10 || r.Stats().Lights.ClusterOverflow != 0 {
		t.Fatal("dropped lights in dense grid")
	}
	for i := range lights {
		lights[i].Position[2] = 600
	}
	draw(fresh)
	if check("hidden") != 0 {
		t.Fatal("stale entries")
	}
	d.failAlloc = true
	p.Views = append(p.Views, p.Views[0])
	draw(cached)
	if r.views[1].lb.gpu != nil {
		t.Fatal("failed allocation did not fall back")
	}

	// Cross the dispatch threshold with one off-camera light. The same
	// surface must be lit identically on both sides of the transition.
	mesh, err := r.CreateMesh(cube())
	if err != nil {
		t.Fatal(err)
	}
	p = packet([]gfx.MeshID{mesh}, 1)
	p.Instances[0].Transform = mgl32.Translate3D(-.5, -.5, -3)
	pixels := func(want GPUClusterStats) []byte {
		t.Helper()
		draw(want)
		img := make([]byte, 64*32*4)
		if err := r.ReadView(0, img); err != nil {
			t.Fatal(err)
		}
		return img
	}
	unlit := pixels(GPUClusterStats{})
	l := gfx.Light{Type: gfx.LightPoint, Position: mgl32.Vec3{0, 0, -2.4}, Intensity: .05, Range: 1.4, Color: mgl32.Vec3{1, .3, .1}}
	for range gpuClusterThreshold - 1 {
		p.Lights = append(p.Lights, l)
	}
	cpu := pixels(GPUClusterStats{})
	if bytes.Equal(cpu, unlit) || r.Stats().Lights.ClusterOverflow != 0 {
		t.Fatal("expected a lit surface with no overflow")
	}
	l.Position[2] = 5
	p.Lights = append(p.Lights, l)
	if !bytes.Equal(cpu, pixels(fresh)) {
		t.Fatal("CPU and GPU lighting differ")
	}
	p.Lights = p.Lights[:gpuClusterThreshold-1]
	if !bytes.Equal(cpu, pixels(GPUClusterStats{})) {
		t.Fatal("returning to CPU changed lighting")
	}

	// A glTF spotlight can start falling off at the axis and illuminate
	// a whole hemisphere. Exercise both binners with the same pixel readback.
	if budget == DefaultLocalLights {
		for i := range p.Lights {
			spot := &p.Lights[i]
			spot.Type, spot.Outer = gfx.LightSpot, math.Pi/2
			spot.Direction = mgl32.Vec3{0, 0, -1}
		}
		soft := pixels(GPUClusterStats{})
		p.Lights = append(p.Lights, l) // off camera
		if bytes.Equal(soft, unlit) || !bytes.Equal(soft, pixels(fresh)) {
			t.Fatal("hemisphere spotlight is dark or CPU and GPU lists disagree")
		}
		for i := range p.Lights[:len(p.Lights)-1] {
			p.Lights[i].Inner = 1.2
		}
		if bytes.Equal(soft, pixels(cached)) {
			t.Fatal("changing only the spot inner angle did not change the pixels")
		}
	}

	// View 1 took the CPU fallback during allocation. Fill all cells in
	// both views. The old shared index limit starved the triangle's depth
	// slice. Only the last light contributes blue, testing the last selected slot.
	p.Views = append(p.Views, p.Views[0])
	l.Position[2] = -2.4
	l.Range = 1000
	l.Color = mgl32.Vec3{1, 0, 0}
	p.Lights = p.Lights[:0]
	for range budget {
		p.Lights = append(p.Lights, l)
	}
	red := pixels(fresh)
	p.Lights[budget-1].Color = mgl32.Vec3{0, 0, 1}
	gpu := pixels(cached)
	other := make([]byte, len(gpu))
	if err := r.ReadView(1, other); err != nil {
		t.Fatal(err)
	}
	if r.views[1].lb.onGPU || !bytes.Equal(gpu, other) {
		t.Fatal("dense CPU and GPU views differ")
	}
	for i := 2; i < len(gpu); i += 4 {
		if gpu[i] > red[i] {
			return
		}
	}
	t.Fatalf("light %d did not illuminate the surface", budget-1)
}

func TestClusterLocalLightBudgets(t *testing.T) {
	for _, budget := range []int{-1, MaxLights + 1} {
		d := null.New(null.Config{})
		if r, err := New(d, Config{LocalLights: budget}); err == nil {
			r.Close()
			t.Errorf("accepted invalid light budget %d", budget)
		}
		d.Close()
	}
	for _, budget := range []int{0, 1, 31, 32, 33, 255, 257, 512, 769, MaxLights} {
		t.Run(strconv.Itoa(budget), func(t *testing.T) {
			r, d := newRenderer(t, null.Config{}, Config{LocalLights: budget, ProbeSize: 16})
			defer closeAll(t, r, d)
			want := budget
			if want == 0 {
				want = DefaultLocalLights
			}
			probe, err := r.CreateProbe("room")
			if err != nil {
				t.Fatal(err)
			}
			p := packet(nil, 0)
			p.Probes = []gfx.ProbePlacement{{Probe: probe, BoxMin: mgl32.Vec3{-1, -1, -1}, BoxMax: mgl32.Vec3{1, 1, 1}}}
			for range want + 3 {
				p.Lights = append(p.Lights, gfx.Light{Type: gfx.LightPoint, Position: mgl32.Vec3{0, 0, -2}, Range: 1000, Color: mgl32.Vec3{1, 1, 1}, Intensity: 1})
			}
			// Admit the brightest late arrival before the dimmer ties.
			p.Lights[want+2].Intensity = 10
			if err := r.Render(p); err != nil {
				t.Fatal(err)
			}
			if stats := r.Stats().Lights; stats.Lights != want || stats.Overflow != 3 || stats.ClusterOverflow != 0 {
				t.Fatal(stats)
			}
			v := &r.views[0]
			if v.picked[want+2] != v.frames || v.picked[want-1] == v.frames {
				t.Fatal("budget ignored light priority")
			}
			for _, lb := range []*lightBuffers{&v.lb, &r.shared.capLights} {
				ids := clusterList(t, lb, 0)
				if len(ids) != want || int(ids[want-1]) != want-1 {
					t.Fatalf("wrong cluster: %d lights, want %d", len(ids), want)
				}
			}
			// Returning to a tiny packet must clear the high occupancy bits.
			p.Lights = p.Lights[:1]
			if err := r.Render(p); err != nil {
				t.Fatal(err)
			}
			if n := len(clusterList(t, &r.views[0].lb, 0)); n != 1 {
				t.Fatalf("stale lights: %d", n)
			}
		})
	}
}

// Measure moving-camera clustering and submission without mesh shading.
// Wait for the last submission so the benchmark includes queued GPU work.
func BenchmarkVulkanLightBudget(b *testing.B) {
	if os.Getenv("GOD3_GFX_BACKEND") != "vulkan" {
		b.Skip("set GOD3_GFX_BACKEND=vulkan")
	}
	dev, err := wgpu.Open(wgpu.Config{Backend: gfx.BackendVulkan, NoFallback: true})
	if err != nil {
		b.Fatal(err)
	}
	defer dev.Close()
	for _, budget := range []int{DefaultLocalLights, 512, MaxLights} {
		for _, gpu := range []bool{false, true} {
			name := "CPU"
			if gpu {
				name = "GPU"
			}
			b.Run(strconv.Itoa(budget)+"/"+name, func(b *testing.B) {
				r, err := New(dev, Config{LocalLights: budget, GPUClusters: gpu, ShadowSize: 64, ProbeSize: 16, NoBackgroundPrewarm: true})
				if err != nil {
					b.Fatal(err)
				}
				defer r.Close()
				if err := r.PrewarmBuiltins(); err != nil {
					b.Fatal(err)
				}
				p := clusterPacketForBudget(budget)
				draw := func() {
					p.Frame++
					p.Views[0].View = mgl32.Translate3D(float32(p.Frame%100)*.01, 0, 0)
					if err := r.Render(p); err != nil {
						b.Fatal(err)
					}
				}
				for range 30 {
					draw()
				}
				if err := dev.Wait(r.last); err != nil {
					b.Fatal(err)
				}
				if gpu && r.GPUClusterStats().Dispatched != 1 {
					b.Fatal("GPU clustering unavailable")
				}
				b.ResetTimer()
				for range b.N {
					draw()
				}
				if err := dev.Wait(r.last); err != nil {
					b.Fatal(err)
				}
				b.StopTimer()
				b.ReportMetric(float64(r.Stats().Lights.Lights), "lights/frame")
			})
		}
	}
}
