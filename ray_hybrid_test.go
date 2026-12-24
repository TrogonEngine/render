package render

import (
	"image/color"
	"math"
	"testing"

	"github.com/go-gl/mathgl/mgl32"
	"github.com/trogonengine/core/contracts/gfx"
	"github.com/trogonengine/render/testscene"
)

func TestHybridReflectionPixels(t *testing.T) {
	sideBySide(t)
	hybridReflectionPixels(t, newStage(t, 128, 128, Config{AntiAliasing: AATemporal}), false)
}

func hybridReflectionPixels(t *testing.T, s *stage, native bool) {
	t.Helper()
	p := s.p
	p.Environment.RayTracing = true
	p.Environment.Exposure = 1
	p.Environment.Intensity = .001
	white := mgl32.Vec4{1, 1, 1, 1}
	mat := func(rough float32) gfx.MaterialID {
		id, err := s.r.CreateMaterial(&gfx.MaterialDesc{Params: gfx.MaterialParams{BaseColor: white, Roughness: rough, Metallic: 1}})
		if err != nil {
			t.Fatal(err)
		}
		return id
	}
	mirror := mat(.04)
	// A panel whose full raster shading and reduced ray shading differ.
	id, err := s.r.CreateMaterial(&gfx.MaterialDesc{Features: []string{"UNLIT"}, DoubleSided: true, Params: gfx.MaterialParams{BaseColor: mgl32.Vec4{0, 1, 0, 1}, Emissive: mgl32.Vec3{0, .35, 0}, Roughness: 1}})
	if err != nil {
		t.Fatal(err)
	}
	cube := s.mesh(testscene.CubeMesh())
	plate := func(x, z, angle, r float32) mgl32.Mat4 {
		return mgl32.Translate3D(x, 0, z).Mul4(mgl32.HomogRotate3DY(angle)).Mul4(mgl32.Scale3D(r, r, .015))
	}
	p.Instances = []gfx.Instance{
		{Mesh: cube, Material: mirror, Color: white, Transform: plate(0, -3, 0, 1.8)},
		{Mesh: cube, Material: mirror, Color: white, Transform: plate(0, 4, -math.Pi/4, 2)},
		{Mesh: cube, Material: id, Color: white, Transform: plate(3, 4, math.Pi/2, 1.6)},
	}
	draw := func() color.NRGBA {
		p.Frame++
		c := s.draw().NRGBAAt(64, 64)
		if !s.r.views[0].rtOn || s.r.HardwareRayQueriesActive() != native {
			t.Fatalf("expected active rays, native=%v", native)
		}
		return c
	}
	two := draw()
	p.Instances[1].Transform = plate(0, 4, 0, 2)
	facing := draw()
	t.Logf("two specular hits %v facing mirrors %v", two, facing)
	if int(two.G)-int(facing.G) < 90 {
		t.Error("second mirror did not reveal off-camera emitter")
	}
	// Rotate the first mirror so the emitting target appears on screen.
	p.Instances[0].Transform = plate(0, -6, math.Pi/6, 2)
	p.Instances[1] = p.Instances[2]
	p.Instances = p.Instances[:2]
	p.Instances[1].Transform = plate(1.6, -5.08, 0, .7)
	p.Views[0].Lens.Cut = true
	cold := draw()
	p.Views[0].Lens.Cut = false
	warm := draw()
	for range 7 {
		warm = draw()
	}
	if s.r.frame.RayHistory != 1 {
		t.Error("temporal ray history did not activate")
	}
	// Move along the reflection ray until the target is outside the
	// viewport. Its contribution must survive the screen boundary.
	p.Instances[1].Transform = plate(4, -3.7, 0, 1)
	off := draw()
	for range 4 {
		off = draw()
	}
	t.Logf("cold %v on screen %v off screen %v", cold, warm, off)
	if int(warm.G)-int(cold.G) < 8 || off.G < 100 || int(warm.G)-int(off.G) < 8 {
		t.Error("screen detail or offscreen continuity missing")
	}
	p.Instances[0].Material = mat(.18)
	for range 9 {
		off = draw()
	}
	if off.G < 65 {
		t.Errorf("rough mirror lost the emitter: %v", off)
	}
	p.Views[0].Lens.Cut = true
	p.Instances = p.Instances[:1]
	if dark := draw(); dark.G > 20 || s.r.frame.RayHistory != 0 {
		t.Errorf("stale cut: %v", dark)
	}
}
