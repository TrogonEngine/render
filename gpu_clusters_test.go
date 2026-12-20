package render

import (
	"bytes"
	"encoding/binary"
	"errors"
	"os"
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
	if strings.HasSuffix(c.Label, ".clusters") || c.Label == "cluster.indices" {
		if d.failAlloc && c.Label == "cluster.indices" {
			return 0, gfx.ErrUnsupported
		}
		c.Usage |= gfx.BufferCopySrc
	}
	return d.Device.CreateBuffer(&c)
}
func (d *readableClusterDevice) Submit(l *gfx.CommandList) (gfx.SubmissionIndex, error) {
	if d.failSubmit {
		return 0, gfx.ErrUnsupported
	}
	return d.Device.Submit(l)
}

func clusterPacket() *gfx.FramePacket {
	p := packet(nil, 0)
	p.Views[0].Proj = gfx.PerspectiveReverseZ(1, 16./9, .1)
	for i := range MaxLights {
		p.Lights = append(p.Lights, gfx.Light{Type: gfx.LightType(i % 2), Position: mgl32.Vec3{float32(i%16) - 8, 2, -float32(i/16) - 1}, Intensity: 1, Range: 5, Direction: mgl32.Vec3{0, -1, -1}, Color: mgl32.Vec3{1, 1, 1}})
	}
	return p
}

func TestClusterComputeFallback(t *testing.T) {
	r, d := newRenderer(t, null.Config{}, Config{GPUClusters: true})
	defer closeAll(t, r, d)
	if err := r.Render(clusterPacket()); err != nil {
		t.Fatal(err)
	}
	if r.GPUClusterStats() != (GPUClusterStats{}) || r.views[0].lb.gpu != nil || len(r.views[0].lb.indexData) == 0 {
		t.Fatal("expected CPU lists on null device")
	}
}

func TestVulkanClusterLists(t *testing.T) {
	if os.Getenv("GOD3_GFX_BACKEND") != "vulkan" {
		t.Skip("set GOD3_GFX_BACKEND=vulkan")
	}
	dev, err := wgpu.Open(wgpu.Config{Backend: gfx.BackendVulkan, NoFallback: true})
	if err != nil {
		t.Fatal(err)
	}
	defer func() {
		if err := dev.Close(); err != nil {
			t.Error(err)
		}
	}()
	d := &readableClusterDevice{Device: dev}
	r, err := New(d, Config{GPUClusters: true, ShadowSize: 64, ProbeSize: 16, NoBackgroundPrewarm: true})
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
	p := clusterPacket()
	headers := make([]byte, clusterCount*8)
	ids := make([]byte, gpuClusterBytes)
	draw := func(want GPUClusterStats) {
		t.Helper()
		if err := r.Render(p); err != nil {
			t.Fatal(err)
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
			count := int(binary.LittleEndian.Uint32(headers[i*8+4:]))
			if start != MaxLights*i || count > MaxLights {
				t.Fatalf("%s: cluster %d bad range %d %d", stage, i, start, count)
			}
			x, y, z := int32(i%clusterTilesX), int32(i/clusterTilesX%clusterTilesY), int32(i/(clusterTilesX*clusterTilesY))
			n := 0
			for j := range lb.len() {
				b := &lb.bins[j]
				s := b.span
				if x < s.x0 || x > s.x1 || y < s.y0 || y > s.y1 || z < s.z0 || z > s.z1 || !scalarClusterHit(b.reach, &lb.bounds[i]) {
					continue
				}
				if n >= count || int(binary.LittleEndian.Uint32(ids[(start+n)*4:])) != j {
					t.Fatalf("%s: cluster %d index %d/%d want light %d", stage, i, n, count, j)
				}
				n++
			}
			if n != count {
				t.Fatalf("%s: cluster %d got %d want %d", stage, i, count, n)
			}
			total += count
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
	if check("dense") <= maxClusterIndices || r.Stats().Lights.ClusterOverflow != 0 {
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
}
