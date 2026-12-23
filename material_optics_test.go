package render

import (
	"testing"

	"github.com/go-gl/mathgl/mgl32"
	"github.com/trogonengine/core/contracts/assets"
	"github.com/trogonengine/core/contracts/gfx"
	"github.com/trogonengine/render/testscene"
)

func TestMaterialOpticsPixels(t *testing.T) {
	s := newStage(t, 49, 49, Config{AntiAliasing: AAOff})
	white := mgl32.Vec3{1, 1, 1}
	s.p.Environment.Sky = gfx.Sky{Zenith: white, Horizon: white, Ground: white}
	s.p.Instances = []gfx.Instance{{Mesh: s.mesh(testscene.CubeMesh()), Transform: mgl32.Translate3D(0, 0, -3), Color: white.Vec4(1)}}
	m := assets.DefaultMaterial()
	m.AlphaMode = assets.AlphaBlend
	m.GlassIOR, m.Roughness = 1.5, 0
	m.BaseColor = [4]float32{1, 0, 0, 1}
	m.Optics = gfx.MaterialOptics{UseDielectricF0: true, DielectricF0: mgl32.Vec3{0, .25, .5}}
	for _, f := range []float32{.25, .5, 1} {
		m.Optics.Transmission = f
		d := m.MaterialDesc(nil)
		id, err := s.r.CreateMaterial(&d)
		if err != nil {
			t.Fatal(err)
		}
		s.p.Instances[0].Material = id
		// At normal incidence the red metal contributes only red. The
		// glass fraction adds the green and blue reflectance of the sky.
		wantPixel(t, "partial tinted glass", s.draw(), 24, 24, mgl32.Vec3{1, .25 * f, .5 * f})
	}
}

func TestPackedLayerPixels(t *testing.T) {
	s := newStage(t, 49, 49, Config{AntiAliasing: AAOff})
	white := mgl32.Vec3{1, 1, 1}
	s.p.Environment.Sky = gfx.Sky{Zenith: white, Horizon: white, Ground: white}
	s.p.Instances = []gfx.Instance{{Mesh: s.mesh(testscene.CubeMesh()), Transform: mgl32.Translate3D(0, 0, -3), Color: white.Vec4(1)}}
	tex, err := s.r.UploadTexture(&gfx.TextureData{Label: "layers", Width: 1, Height: 1, Format: gfx.FormatRGBA8Unorm, Mips: [][]byte{{128, 255, 255, 128}}})
	if err != nil {
		t.Fatal(err)
	}
	m := assets.DefaultMaterial()
	m.AlphaMode = assets.AlphaBlend
	m.GlassIOR, m.Roughness = 1.5, 0
	m.BaseColor = [4]float32{1, 0, 0, 1}
	m.Optics = gfx.MaterialOptics{UseDielectricF0: true, DielectricF0: mgl32.Vec3{0, .5, 1}}
	for _, mask := range []int{0, 1, 2, 3} {
		m.Optics.PackedCoat = mask&1 != 0
		m.Optics.PackedGlass = mask&2 != 0
		d := m.MaterialDesc(nil)
		d.Textures.MetallicRoughness, d.Textures.Occlusion = tex, tex
		d.Params.Occlusion = 0.0001
		id, err := s.r.CreateMaterial(&d)
		if err != nil {
			t.Fatal(err)
		}
		s.p.Instances[0].Material = id
		// Specular weight (occlusion alpha) and transmission (MR red)
		// independently modulate reflected sky in the glass fraction.
		f := float32(1)
		if m.Optics.PackedGlass {
			f *= 128.0 / 255
		}
		if m.Optics.PackedCoat {
			f *= 128.0 / 255
		}
		wantPixel(t, "packed layer maps", s.draw(), 24, 24, mgl32.Vec3{1, .5 * f, f})
	}
}
