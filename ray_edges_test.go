package render

import (
	"testing"

	"github.com/go-gl/mathgl/mgl32"
	"github.com/trogonengine/core/contracts/gfx"
	"github.com/trogonengine/render/testscene"
)

// A floor lies in the shadow of a roof. The wall and the boxes on it turn
// their front away from the sun, so no ray is cast for those. The edges
// where they meet must stay as dark as the floor around them.
func TestTracedSunStopsAtEdges(t *testing.T) {
	sideBySide(t)
	s := newStage(t, 160, 120, Config{AntiAliasing: AAOff})
	p := s.p
	p.Environment = gfx.Environment{RayTracing: true, Intensity: .001, Exposure: 1, NoBloom: true}
	p.Sun = gfx.DirectionalLight{Direction: mgl32.Vec3{0, -1, .3}, Color: mgl32.Vec3{4, 4, 4}, Shadows: true}
	white := mgl32.Vec4{1, 1, 1, 1}
	cube := s.mesh(testscene.CubeMesh())
	box := func(at, size mgl32.Vec3) {
		p.Instances = append(p.Instances, gfx.Instance{Mesh: cube, Color: white,
			Transform: mgl32.Translate3D(at.Elem()).Mul4(mgl32.Scale3D(size.Elem()))})
	}
	box(mgl32.Vec3{0, -1.2, -4}, mgl32.Vec3{12, .2, 12})
	box(mgl32.Vec3{0, 0, -6}, mgl32.Vec3{12, 6, .2})
	// Taller than the camera: a top seen as a sliver thinner than the trace's
	// two-pixel cells has no cell of its own to say that it is in shadow.
	box(mgl32.Vec3{-.7, -.5, -3.6}, mgl32.Vec3{.8, 1.4, .8})
	box(mgl32.Vec3{.9, -.4, -4.4}, mgl32.Vec3{.6, 1.6, .6})
	brightest := func() (most uint8, x, y int) {
		p.Frame++
		img := s.draw()
		if !s.r.views[0].rtOn {
			t.Fatal("ray tracing is off")
		}
		for i := 0; i < len(img.Pix); i += 4 {
			if v := max(img.Pix[i], img.Pix[i+1], img.Pix[i+2]); v > most {
				most, x, y = v, i%img.Stride/4, i/img.Stride
			}
		}
		return
	}
	if v, _, _ := brightest(); v < 150 {
		t.Fatalf("the sun lights the open scene by %d only", v)
	}
	box(mgl32.Vec3{0, 4, -4}, mgl32.Vec3{40, .2, 40})
	if v, x, y := brightest(); v > 30 {
		t.Errorf("sunlight of %d leaks into the shadow at %d, %d", v, x, y)
	}
}
