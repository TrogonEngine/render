package render

import (
	"math"
	"testing"

	"github.com/go-gl/mathgl/mgl32"
	"github.com/trogonengine/core/contracts/gfx"
)

// Look down at a flat floor. A second plane above the camera blocks the
// sun across the left half of the image. The shadow edge is vertical.
func penumbraScene(t testing.TB, w, h uint32) (*gfx.FramePacket, func() []byte) {
	r := cloudRenderer(t)
	gameShadowFilters(t, r)
	id, err := r.CreateMesh(&gfx.MeshData{Label: "plane", Vertices: []float32{
		-32, 0, 32, 0, 1, 0,
		32, 0, 32, 0, 1, 0,
		32, 0, -32, 0, 1, 0,
		-32, 0, -32, 0, 1, 0,
	}, Indices: []uint32{0, 1, 2, 0, 2, 3, 0, 2, 1, 0, 3, 2}})
	if err != nil {
		t.Fatal(err)
	}
	p := packet([]gfx.MeshID{id}, 2)
	p.Instances[1].Transform = mgl32.Translate3D(-32, 8, 0)
	p.Views[0].Width, p.Views[0].Height = w, h
	p.Views[0].View = mgl32.LookAtV(mgl32.Vec3{0, 6, 0}, mgl32.Vec3{}, mgl32.Vec3{0, 0, -1})
	p.Environment.NoBloom, p.Environment.NoAO, p.Environment.NoContactShadows = true, true, true
	p.Sun.Shadows = true
	p.Sun.ShadowDistance = 10
	p.Sun.Angle = .22
	img := make([]byte, w*h*4)
	return p, func() []byte {
		p.Frame++
		if err := r.Render(p); err != nil {
			t.Fatal(err)
		}
		if err := r.ReadView(0, img); err != nil {
			t.Fatal(err)
		}
		return img
	}
}

func TestPenumbra(t *testing.T) {
	const w, h = 256, 128
	p, draw := penumbraScene(t, w, h)
	previous := 0
	for _, a := range []float32{.04, .22} {
		p.Sun.Angle = a
		img := draw()
		// Each column sees the same blocker coverage along its length.
		// Measure variation around the column mean and require a broad
		// transition as well, so a sharp or missing shadow cannot pass.
		width := 0
		var total float64
		for x := w / 4; x < 3*w/4; x++ {
			var sum, sq float64
			for y := h / 4; y < 3*h/4; y++ {
				l := float64(img[4*(y*w+x)])
				sum += l
				sq += l * l
			}
			mean := sum / (h / 2)
			if mean > 115 && mean < 220 {
				width++
			}
			total += sq - sum*mean
		}
		rms := math.Sqrt(total / (w * h / 4))
		if rms > 2.8 || width <= previous+5 || width > w/3 {
			t.Fatalf("sun angle %g: edge variation %.2f, transition width %d (previous %d)", a, rms, width, previous)
		}
		previous = width
	}
}

// Includes submission and readback. Set GOD3_GFX_BACKEND=vulkan for timing.
func BenchmarkPenumbra(b *testing.B) {
	_, draw := penumbraScene(b, 640, 320)
	for range 4 {
		draw()
	}
	for b.Loop() {
		draw()
	}
}

// Looking straight down, light the plane close to grazing incidence.
// With no blocker its own depth must never produce mottled dark patches.
func TestObliqueReceiver(t *testing.T) {
	const w, h = 168, 96
	p, draw := penumbraScene(t, w, h)
	p.Instances = p.Instances[:1]
	p.Sun.Direction = mgl32.Vec3{.78, -.26, .62}.Normalize()
	p.Sun.Color = mgl32.Vec3{4, 4, 4}
	p.Sun.Angle = .09
	p.Sun.Shadows = false
	plain := append([]byte(nil), draw()...)
	p.Sun.Shadows = true
	shaded := draw()
	var sq float64
	var worst, n int
	for y := 16; y < h-16; y++ {
		for x := 16; x < w-16; x++ {
			k := 4 * (y*w + x)
			d := int(plain[k]) - int(shaded[k])
			worst = max(worst, d)
			sq += float64(d * d)
			n++
		}
	}
	rms := math.Sqrt(sq / float64(n))
	t.Logf("unoccluded receiver: RMS %.2f, worst %d", rms, worst)
	if plain[4*(w*h/2+w/2)] < 80 || rms > 1 || worst > 5 {
		t.Fatal("spurious self shadow")
	}
}
