package render

import (
	"bytes"
	"os"
	"testing"

	"github.com/go-gl/mathgl/mgl32"
	"github.com/trogonengine/core/contracts/gfx"
	"github.com/trogonengine/render/wgpu"
)

func cloudRenderer(t testing.TB) *Renderer {
	t.Helper()
	backend := gfx.Backend(os.Getenv("GOD3_GFX_BACKEND"))
	if backend == "" {
		backend = gfx.BackendSoftware
	}
	dev, err := wgpu.Open(wgpu.Config{Backend: backend})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := dev.Close(); err != nil {
			t.Error(err)
		}
	})
	r, err := New(dev, Config{ShadowSize: 64, ProbeSize: 16, NoBackgroundPrewarm: true})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := r.Close(); err != nil {
			t.Error(err)
		}
	})
	if err := r.PrewarmBuiltins(); err != nil {
		t.Fatal(err)
	}
	return r
}

// Render a sky-only frame to isolate the cloud march from fog and terrain.
func cloudSky(t testing.TB, width, height uint32) func(gfx.CloudLayer) []byte {
	r := cloudRenderer(t)
	p := packet(nil, 0)
	p.Views[0].Width, p.Views[0].Height = width, height
	p.Sun.Direction = mgl32.Vec3{-.16, -.22, 1}
	p.Environment.NoBloom, p.Environment.NoAO = true, true
	img := make([]byte, width*height*4)
	return func(layer gfx.CloudLayer) []byte {
		p.Frame++
		p.Environment.Clouds = layer
		if err := r.Render(p); err != nil {
			t.Fatal(err)
		}
		if err := r.ReadView(0, img); err != nil {
			t.Fatal(err)
		}
		return img
	}
}

func TestCloudLayerBoundary(t *testing.T) {
	// The middle row looks exactly along the cloud base. Full coverage
	// must still taper to clear air there, including at the minimum budget.
	const stride = 66 * 4
	draw := cloudSky(t, 66, 33)
	clear := bytes.Clone(draw(gfx.CloudLayer{}))
	for _, steps := range []int{1, 16, 48} {
		layer := gfx.CloudLayer{Thickness: 40, Density: .1, Coverage: 1, Steps: steps}
		img := draw(layer)
		if !bytes.Equal(img[16*stride:], clear[16*stride:]) || bytes.Equal(img[:16*stride], clear[:16*stride]) {
			t.Fatalf("cloud escaped its base or disappeared at %d steps", steps)
		}
		layer.BaseHeight = -40
		img = draw(layer)
		if !bytes.Equal(img[:17*stride], clear[:17*stride]) || bytes.Equal(img[17*stride:], clear[17*stride:]) {
			t.Fatalf("cloud escaped its top or disappeared at %d steps", steps)
		}
	}
}

// Includes readback so the benchmark waits for the GPU to finish each sky.
func BenchmarkCloudSky(b *testing.B) {
	draw := cloudSky(b, 800, 400)
	layer := gfx.CloudLayer{BaseHeight: -16, Thickness: 113, Density: .0048, Coverage: .296, Scale: 123, Distance: 1850, Steps: 16}
	for range 4 {
		draw(layer)
	}
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		layer.Offset = mgl32.Vec2{56, -59 + float32(i)*.175}
		draw(layer)
	}
}
