package render

import (
	"testing"

	"github.com/go-gl/mathgl/mgl32"
	"github.com/trogonengine/core/contracts/gfx"
)

// A vertical panel straddling the floor should light it like the visible
// half alone. Halving the intensity preserves the radiance per unit area.
func TestAreaLightHorizon(t *testing.T) {
	r := effectsRenderer(t)
	panel := gfx.Light{Type: gfx.LightRect, Position: mgl32.Vec3{0, 0, -1.5},
		Direction: mgl32.Vec3{0, 0, 1}, Up: mgl32.Vec3{0, 1, 0},
		Color: mgl32.Vec3{1, 1, 1}, Intensity: 1.2, Range: 12, Width: 2, Height: 2}
	top := panel
	top.Height, top.Position[1], top.Intensity = 1, .5, panel.Intensity/2
	want := areaScene(t, r, top)
	if luma(want(32, 32)) < 80 {
		t.Fatal("missing light from the upper half")
	}
	compare := func(light gfx.Light, ref func(int, int) [3]byte) {
		t.Helper()
		got := areaScene(t, r, light)
		for _, x := range []int{24, 32, 40} {
			for _, y := range []int{30, 34, 38} {
				a, b := luma(got(x, y)), luma(ref(x, y))
				if d := a - b; d < -6 || d > 6 {
					t.Fatalf("light %v up %v at %d,%d: clipped %d, reference %d", light.Type, light.Up, x, y, a, b)
				}
			}
		}
	}
	// Vary which corner starts the clipped polygon, including a case
	// where the closing edge crosses the horizon.
	for _, up := range []mgl32.Vec3{{0, 1, 0}, {1, 0, 0}, {0, -1, 0}, {-1, 0, 0}} {
		panel.Up = up
		compare(panel, want)
	}
	top.Position[1] = -.5
	if c := luma(areaScene(t, r, top)(32, 32)); c > 3 {
		t.Fatal("light leaked from below the floor", c)
	}

	// A quarter turn moves the octagon's starting corner by two vertices.
	// Offset its centre so that the horizon cuts across two edges.
	disc := panel
	disc.Type, disc.Position[1] = gfx.LightDisc, .25
	want = areaScene(t, r, disc)
	if luma(want(32, 32)) < 80 {
		t.Fatal("missing light from the clipped disc")
	}
	disc.Up = mgl32.Vec3{0, 1, 0}
	compare(disc, want)
	disc.Position[1] = -1.1
	if c := luma(areaScene(t, r, disc)(32, 32)); c > 3 {
		t.Fatal("disc light leaked from below the floor", c)
	}
}
