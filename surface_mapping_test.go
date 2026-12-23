package render

import (
	"bytes"
	"os"
	"testing"

	"github.com/go-gl/mathgl/mgl32"
	"github.com/trogonengine/core/contracts/gfx"
	"github.com/trogonengine/render/testscene"
)

func TestWeatherExposurePixels(t *testing.T) {
	if os.Getenv("GOD3_GFX_BACKEND") != "vulkan" {
		t.Skip("requires Vulkan")
	}
	s := newStage(t, 128, 128, Config{NoBackgroundPrewarm: true, DisableRayTracing: true, AntiAliasing: AAOff})
	s.p.Sun = gfx.DirectionalLight{Direction: mgl32.Vec3{0, -1, 0}, Color: mgl32.Vec3{1, 1, 1}, Ambient: .1}
	s.p.Views[0].View = mgl32.LookAtV(mgl32.Vec3{0, 3, 0}, mgl32.Vec3{}, mgl32.Vec3{0, 0, -1})
	mesh := s.mesh(testscene.CubeMesh())
	for _, amount := range []float32{0, 1} {
		g := &gfx.SurfaceGraph{Nodes: []gfx.PixelNode{{Op: "parameter", Value: amount}}, Outputs: map[string]int{"weather_exposure": 1}}
		id, err := s.r.CreateMaterial(&gfx.MaterialDesc{Surface: g, Params: gfx.MaterialParams{BaseColor: mgl32.Vec4{.35, .2, .04, 1}, Roughness: .87}})
		if err != nil {
			t.Fatal(err)
		}
		s.p.Instances = []gfx.Instance{{Mesh: mesh, Material: id, Transform: mgl32.Scale3D(2, .1, 2), Color: mgl32.Vec4{1, 1, 1, 1}}}
		draw := func(c gfx.Climate) []byte {
			s.p.Frame++
			s.p.Environment.Climate = c
			return bytes.Clone(s.draw().Pix)
		}
		dry := draw(gfx.Climate{})
		storm := gfx.Climate{Wetness: 1, Puddles: 1, Rain: 1, Seconds: 1}
		wet := draw(storm)
		if bytes.Equal(wet, dry) != (amount == 0) {
			t.Fatalf("unexpected wet surface response, exposure %g", amount)
		}
		storm.Seconds = 1.28
		if bytes.Equal(wet, draw(storm)) != (amount == 0) {
			t.Fatalf("unexpected ripple motion, exposure %g", amount)
		}
		storm.Rain = 0
		calm := draw(storm)
		storm.Seconds += .25
		if !bytes.Equal(calm, draw(storm)) || bytes.Equal(calm, dry) != (amount == 0) {
			t.Fatalf("standing water moved or dried after rain, exposure %g", amount)
		}
		if bytes.Equal(dry, draw(gfx.Climate{Snow: 1})) != (amount == 0) {
			t.Fatalf("unexpected snow coverage, exposure %g", amount)
		}
	}
}

// A constant swatch should have the same brightness on small props as on
// walls. The interpolated cofactor normal carries the instance's scale.
func TestTriplanarScalePixels(t *testing.T) {
	if os.Getenv("GOD3_GFX_BACKEND") != "vulkan" {
		t.Skip("requires Vulkan")
	}
	s := newStage(t, 128, 128, Config{NoBackgroundPrewarm: true, DisableRayTracing: true, AntiAliasing: AAOff})
	mesh := s.mesh(testscene.CubeMesh())
	mat, err := s.r.CreateMaterial(&gfx.MaterialDesc{
		Surface: &gfx.SurfaceGraph{Triplanar: true},
		Params:  gfx.MaterialParams{BaseColor: mgl32.Vec4{1, 1, 1, 1}, Roughness: 1, Emissive: mgl32.Vec3{.6, .25, .1}},
	})
	if err != nil {
		t.Fatal(err)
	}
	s.p.Instances = []gfx.Instance{{Mesh: mesh, Material: mat, Color: mgl32.Vec4{1, 1, 1, 1}}}
	sample := func(x, y, z float32) int {
		s.p.Frame++
		s.p.Instances[0].Transform = mgl32.Translate3D(0, 0, -2-z).Mul4(mgl32.Scale3D(x, y, z))
		return int(s.draw().NRGBAAt(64, 64).R)
	}
	ref := sample(1, 1, 1)
	for _, size := range [][3]float32{{.06, .06, .06}, {.04, .13, .26}, {.075, .17, 1}} {
		if got := sample(size[0], size[1], size[2]); ref < 50 || got < ref-2 || got > ref+2 {
			t.Errorf("red at scale %v = %d, full size = %d", size, got, ref)
		}
	}
}

func TestVulkanThinSurfaceLighting(t *testing.T) {
	if os.Getenv("GOD3_GFX_BACKEND") != "vulkan" {
		t.Skip("requires Vulkan")
	}
	s := newStage(t, 96, 96, Config{DisableRayTracing: true, AntiAliasing: AAOff})
	mat, err := s.r.CreateMaterial(&gfx.MaterialDesc{DoubleSided: true, Params: gfx.MaterialParams{BaseColor: mgl32.Vec4{.45, .42, .28, 1}, Roughness: .7}})
	if err != nil {
		t.Fatal(err)
	}
	s.p.Instances = []gfx.Instance{{Mesh: s.mesh(testscene.QuadMesh()), Material: mat, Transform: mgl32.Ident4(), Color: mgl32.Vec4{1, 1, 1, 1}}}
	// Both sides receive the same direct light when viewed from the sun.
	for _, side := range []float32{-1, 1} {
		s.p.Views[0].View = mgl32.LookAtV(mgl32.Vec3{0, side * 3, 0}, mgl32.Vec3{}, mgl32.Vec3{0, 0, -1})
		s.p.Sun = gfx.DirectionalLight{Direction: mgl32.Vec3{0, -side, 0}, Color: mgl32.Vec3{2, 2, 2}}
		lit := s.draw().NRGBAAt(48, 48)
		s.p.Sun.Direction[1] = side
		shaded := s.draw().NRGBAAt(48, 48)
		if int(lit.R) < int(shaded.R)+20 {
			t.Fatalf("incorrect lighting from side %v: %v vs %v", side, lit, shaded)
		}
	}
}
