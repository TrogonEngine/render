package render

import (
	"testing"

	"github.com/go-gl/mathgl/mgl32"
	"github.com/trogonengine/core/contracts/gfx"
)

// A floor meeting a wall under uniform ambient light should darken at
// the junction, but the 4x4 rotation pattern must not show up along it.
func indoorCorner(t testing.TB, w, h uint32) (*Renderer, *gfx.FramePacket) {
	t.Helper()
	r := cloudRenderer(t)
	corner, err := r.CreateMesh(&gfx.MeshData{Label: "corner", Vertices: []float32{
		-5, 0, 3, 0, 1, 0, 5, 0, 3, 0, 1, 0, 5, 0, -2, 0, 1, 0, -5, 0, -2, 0, 1, 0,
		-5, 0, -2, 0, 0, 1, 5, 0, -2, 0, 0, 1, 5, 5, -2, 0, 0, 1, -5, 5, -2, 0, 0, 1,
	}, Indices: []uint32{0, 1, 2, 0, 2, 3, 4, 5, 6, 4, 6, 7}})
	if err != nil {
		t.Fatal(err)
	}

	p := packet([]gfx.MeshID{corner}, 1)
	v := &p.Views[0]
	v.Width, v.Height = w, h
	v.View = mgl32.LookAtV(mgl32.Vec3{0, 1, 0}, mgl32.Vec3{0, 0, -2}, mgl32.Vec3{0, 1, 0})
	p.Environment.NoBloom = true
	p.Sun.Ambient = 1
	p.Sun.Direction = mgl32.Vec3{0, 1, 0}
	return r, p
}

func TestIndoorShadowContinuity(t *testing.T) {
	const w, h = 128, 64
	r, p := indoorCorner(t, w, h)
	p.Frame++
	if err := r.Render(p); err != nil {
		t.Fatal(err)
	}
	img := make([]byte, 4*w*h)
	if err := r.ReadView(0, img); err != nil {
		t.Fatal(err)
	}
	// Compare the central half of each scanline, away from the viewport
	// edges. Only a small variation from rounding and view angle is expected.
	for y := h / 4; y < 3*h/4; y++ {
		lo, hi := 255, 0
		for x := w / 4; x < 3*w/4; x++ {
			l := int(img[4*(y*w+x)])
			lo, hi = min(lo, l), max(hi, l)
		}
		if hi-lo > 3 {
			t.Fatalf("visible occlusion pattern along row %d: intensity %d..%d", y, lo, hi)
		}
	}
	at := func(y int) int { return int(img[4*(y*w+w/2)]) }
	if at(h/2)+10 > min(at(h/4), at(3*h/4)) {
		t.Fatal("missing contact shadow at the corner")
	}
}

// Includes submission and readback. Set GOD3_GFX_BACKEND=vulkan for timing.
func BenchmarkIndoorShadows(b *testing.B) {
	const w, h = 640, 360
	r, p := indoorCorner(b, w, h)
	img := make([]byte, 4*w*h)
	draw := func() {
		p.Frame++
		if err := r.Render(p); err != nil {
			b.Fatal(err)
		}
		if err := r.ReadView(0, img); err != nil {
			b.Fatal(err)
		}
	}
	for range 4 {
		draw()
	}
	for b.Loop() {
		draw()
	}
}
