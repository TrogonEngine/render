package render

import (
	"math"
	"os"
	"testing"

	"github.com/go-gl/mathgl/mgl32"
	"github.com/trogonengine/core/contracts/gfx"
	"github.com/trogonengine/render/testscene"
)

func TestVulkanGlassSmoke(t *testing.T) {
	if testing.Short() || os.Getenv("GOD3_GFX_BACKEND") != "vulkan" {
		t.Skip("requires Vulkan")
	}
	for _, aa := range []AntiAliasing{AAOff, AAMSAA4x} {
		s := newStage(t, 128, 128, Config{NoBackgroundPrewarm: true, AntiAliasing: aa, OrderIndependentTransparency: true})
		if err := s.r.AddParticleShader("plain", plainSurface); err != nil {
			t.Fatal(err)
		}
		p := s.p
		p.Looks = []gfx.ParticleLook{{Shader: gfx.ParticleShaderOf("plain")}}
		p.Billboards = []gfx.Billboard{{Position: mgl32.Vec3{0, 0, -2}, HalfSize: mgl32.Vec2{.32, .32}, Color: mgl32.Vec4{0, 0, 1, .5}, Look: 1}}
		q := s.mesh(testscene.QuadMesh())
		white := mgl32.Vec4{1, 1, 1, 1}
		slab := func(z float32, id gfx.MaterialID) gfx.Instance {
			return gfx.Instance{Mesh: q, Material: id, Color: white, Transform: mgl32.Translate3D(0, 0, z).Mul4(mgl32.HomogRotate3DX(math.Pi / 2)).Mul4(mgl32.Scale3D(2, 1, 2))}
		}
		hair, err := s.r.CreateMaterial(&gfx.MaterialDesc{Alpha: gfx.AlphaBlend, Features: []string{"UNLIT"}, Params: gfx.MaterialParams{BaseColor: mgl32.Vec4{0, 1, 0, .5}}})
		if err != nil {
			t.Fatal(err)
		}
		glass := s.surface(gfx.MaterialParams{BaseColor: mgl32.Vec4{1, 1, 1, .5}, GlassIOR: 1, Thickness: .5, Absorption: mgl32.Vec3{0, 32, 32}})
		p.Instances = []gfx.Instance{slab(-6, s.unlit(white)), slab(-3, glass), slab(-4, hair)}
		check := func() {
			img := s.draw()
			if s.r.frame.OpticalBlend != 1 {
				t.Fatal("expected optical compositing")
			}
			// Three half-opacity layers transmit 1/8 of the white wall.
			wantPixel(t, "overlap", img, 64, 64, mgl32.Vec3{5.0 / 12, 5.0 / 12, 5.0 / 12})
		}
		check()
		p.Instances[1], p.Instances[2] = slab(-1, hair), slab(-1.5, glass)
		check()
		p.Instances[1], p.Instances[2] = p.Instances[2], p.Instances[1]
		check()
		before := s.draw().NRGBAAt(64, 64)
		p.Fog = gfx.Fog{Density: .4, Color: mgl32.Vec3{0, 1, 0}}
		mist := s.draw().NRGBAAt(64, 64)
		if mist.G <= before.G || mist.R >= before.R || mist.B >= before.B {
			t.Fatal("fog", before, mist)
		}
		p.Fog = gfx.Fog{}
		p.Views[0].Lens = gfx.Lens{FStop: .8, FocusDistance: .3}
		blur := s.draw()
		p.Views[0].Lens = gfx.Lens{}
		sharp := s.draw()
		peak := 0
		for x := 76; x < 91; x++ {
			peak = max(peak, int(math.Abs(float64(blur.NRGBAAt(x, 64).B)-float64(sharp.NRGBAAt(x, 64).B))))
		}
		t.Log("AA, mixture, fog, edge change", aa, before, mist, peak)
		if peak < 5 {
			t.Fatal("defocus did not spread the smoke edge")
		}
		p.Instances = append(p.Instances, slab(-.8, s.unlit(mgl32.Vec4{0, 0, 0, 1})))
		wantPixel(t, "opaque foreground", s.draw(), 64, 64, mgl32.Vec3{})
		p.Instances = nil
		p.Billboards = nil
		s.draw()
		if s.r.frame.OpticalBlend != 0 {
			t.Fatal("accumulating empty view")
		}
	}
}
