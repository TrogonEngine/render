package render

import (
	"math"
	"testing"

	"github.com/go-gl/mathgl/mgl32"
	"github.com/trogonengine/core/contracts/assets"
	"github.com/trogonengine/core/contracts/gfx"
	"github.com/trogonengine/render/testscene"
)

func TestTransparentLayers(t *testing.T) {
	s := newStage(t, 48, 48, Config{AntiAliasing: AAOff})
	mesh := s.mesh(testscene.CubeMesh())
	surface := assets.DefaultMaterial()
	surface.AlphaMode = assets.AlphaBlend
	surface.BaseColor[3] = .5
	desc := surface.MaterialDesc(nil)
	if desc.Alpha != gfx.AlphaBlend {
		t.Fatal("blend mode lost during import")
	}
	desc.Features = []string{"UNLIT"}
	create := func() gfx.MaterialID {
		id, err := s.r.CreateMaterial(&desc)
		if err != nil {
			t.Fatal(err)
		}
		return id
	}
	first, second := create(), create()
	layer := func(z float32, id gfx.MaterialID, c mgl32.Vec4) gfx.Instance {
		return gfx.Instance{Mesh: mesh, Material: id, Transform: mgl32.Translate3D(0, 0, z).Mul4(mgl32.Scale3D(2, 2, .1)), Color: c}
	}
	red := layer(-2, first, mgl32.Vec4{1, 0, 0, 1})
	green := layer(-3, second, mgl32.Vec4{0, 1, 0, 1})
	wall := layer(-5, s.unlit(mgl32.Vec4{1, 1, 1, 1}), mgl32.Vec4{0, 0, 1, 1})
	hidden := layer(-6, first, mgl32.Vec4{1, 1, 1, 1})
	invisible := layer(-1, second, mgl32.Vec4{1, 1, 1, 0})
	s.p.Instances = []gfx.Instance{red, wall, green, hidden, invisible}
	wantPixel(t, "separate materials and opaque depth", s.draw(), 24, 24, mgl32.Vec3{.5, .25, .25})
	green.Material = first
	s.p.Instances = []gfx.Instance{red, green}
	wantPixel(t, "one batch", s.draw(), 24, 24, mgl32.Vec3{.5, .25, 0})
	s.p.Views[0].View = mgl32.LookAtV(mgl32.Vec3{0, 0, -7}, mgl32.Vec3{}, mgl32.Vec3{0, 1, 0})
	wantPixel(t, "opposite view", s.draw(), 24, 24, mgl32.Vec3{.25, .5, 0})
	s.p.Views[0].View = mgl32.Ident4()
	s.p.Instances = []gfx.Instance{wall}
	wantPixel(t, "opaque only", s.draw(), 24, 24, mgl32.Vec3{0, 0, 1})
}

func TestGlassParameters(t *testing.T) {
	s := newStage(t, 32, 32, Config{AntiAliasing: AAOff})
	d := gfx.MaterialDesc{Alpha: gfx.AlphaBlend, Params: gfx.MaterialParams{BaseColor: mgl32.Vec4{1, 1, 1, .5}, GlassIOR: 1.5, Clearcoat: .5}}
	id, err := s.r.CreateMaterial(&d)
	if err != nil {
		t.Fatal(err)
	}
	m, _ := s.r.material(id)
	if !m.blend || !m.noCast || m.lit.Depth.Write || multisampled(m.lit, true).Depth.Write {
		t.Fatal("glass wrote depth or shadows")
	}
	s.p.Instances = []gfx.Instance{{Mesh: s.mesh(testscene.CubeMesh()), Material: id, Transform: mgl32.Translate3D(0, 0, -4), Color: mgl32.Vec4{1, 1, 1, 1}}}
	s.draw()
	for _, bad := range []float32{.9, 3.1, float32(math.NaN())} {
		d.Params.GlassIOR = bad
		if _, err := s.r.CreateMaterial(&d); err == nil {
			t.Errorf("accepted IOR %v", bad)
		}
	}
	d.Params.GlassIOR = 0
	d.Params.Clearcoat = 1.1
	if _, err := s.r.CreateMaterial(&d); err == nil {
		t.Fatal("accepted clearcoat > 1")
	}
}

func TestSkinScatterTerminator(t *testing.T) {
	s := newStage(t, 32, 32, Config{AntiAliasing: AAOff})
	s.p.Sun.Direction = mgl32.Vec3{1, 0, 0}
	s.p.Sun.Color = mgl32.Vec3{1, 1, 1}
	s.p.Instances = []gfx.Instance{{Mesh: s.mesh(testscene.CubeMesh()), Transform: mgl32.Translate3D(0, 0, -3), Color: mgl32.Vec4{1, 1, 1, 1}}}
	before := s.draw().NRGBAAt(16, 16)
	d := gfx.MaterialDesc{Params: gfx.MaterialParams{BaseColor: mgl32.Vec4{1, 1, 1, 1}, Roughness: .6, Scatter: mgl32.Vec3{1, .2, 0}}}
	id, err := s.r.CreateMaterial(&d)
	if err != nil {
		t.Fatal(err)
	}
	s.p.Instances[0].Material = id
	after := s.draw().NRGBAAt(16, 16)
	if after.R <= before.R || after.G <= before.G || after.B != before.B || after.R <= after.G {
		t.Fatalf("scatter = %v, before %v", after, before)
	}
}

func TestGlassAndCoatPixels(t *testing.T) {
	s := newStage(t, 48, 48, Config{AntiAliasing: AAQuality, SampleCoverage: true})
	white := mgl32.Vec3{1, 1, 1}
	s.p.Environment.Sky = gfx.Sky{Zenith: white, Horizon: white, Ground: white}
	s.p.Instances = []gfx.Instance{{Mesh: s.mesh(testscene.CubeMesh()), Transform: mgl32.Translate3D(0, 0, -3), Color: white.Vec4(1)}}
	makeSurface := func(alpha gfx.AlphaMode, ior, coat float32) {
		d := gfx.MaterialDesc{Alpha: alpha, Params: gfx.MaterialParams{BaseColor: mgl32.Vec4{1, 0, 0, 1}, Metallic: 1, GlassIOR: ior, Clearcoat: coat}}
		id, err := s.r.CreateMaterial(&d)
		if err != nil {
			t.Fatal(err)
		}
		s.p.Instances[0].Material = id
	}
	makeSurface(gfx.AlphaBlend, 1, 0)
	wantPixel(t, "matched IOR", s.draw(), 24, 24, mgl32.Vec3{1, 0, 0})
	makeSurface(gfx.AlphaBlend, 1.5, 0)
	wantPixel(t, "Fresnel at normal incidence", s.draw(), 24, 24, mgl32.Vec3{1, .04, .04})
	makeSurface(gfx.AlphaOpaque, 0, 1)
	wantPixel(t, "coated red metal", s.draw(), 24, 24, mgl32.Vec3{1, .04, .04})
}

func TestThinGlass(t *testing.T) {
	for _, optical := range []bool{false, true} {
		s := newStage(t, 65, 65, Config{AntiAliasing: AAOff, OrderIndependentTransparency: optical})
		white := mgl32.Vec3{1, 1, 1}
		s.p.Environment.Sky = gfx.Sky{Zenith: white, Horizon: white, Ground: white}
		quad := s.mesh(testscene.QuadMesh())
		d := gfx.MaterialDesc{Alpha: gfx.AlphaBlend, Features: []string{"THIN_GLASS"}, Params: gfx.MaterialParams{
			BaseColor: white.Vec4(1), GlassIOR: 1.5, Roughness: .1,
		}}
		id, err := s.r.CreateMaterial(&d)
		if err != nil {
			t.Fatal(err)
		}
		// Red behind clear glass, reflecting a white environment. At normal
		// incidence a single interface reflects 4%, a pane reflects 1/13.
		pane := func(z, yaw float32) mgl32.Mat4 {
			return mgl32.Translate3D(0, 0, z).Mul4(mgl32.HomogRotate3DY(yaw)).Mul4(mgl32.HomogRotate3DX(math.Pi / 2))
		}
		s.p.Instances = []gfx.Instance{
			{Mesh: quad, Material: s.unlit(mgl32.Vec4{1, 0, 0, 1}), Transform: pane(-4, 0), Color: white.Vec4(1)},
			{Mesh: quad, Material: id, Transform: pane(-2, 0), Color: white.Vec4(1)},
		}
		wantPixel(t, "two interfaces", s.draw(), 32, 32, mgl32.Vec3{1, 1.0 / 13, 1.0 / 13})
		s.p.Instances[1].Transform = pane(-2, math.Pi/3)
		wantPixel(t, "oblique pane", s.draw(), 32, 32, mgl32.Vec3{1, .14 / 1.07, .14 / 1.07})
		s.p.Instances[1].Color[3] = .5
		wantPixel(t, "half coverage", s.draw(), 32, 32, mgl32.Vec3{1, .07 / 1.07, .07 / 1.07})
		d.Params.GlassIOR = 1
		matched, err := s.r.CreateMaterial(&d)
		if err != nil {
			t.Fatal(err)
		}
		s.p.Instances[1].Material = matched
		s.p.Instances[1].Color[3] = 1
		wantPixel(t, "index matched at an angle", s.draw(), 32, 32, mgl32.Vec3{1, 0, 0})
		if s.r.cur.refraction != 0 {
			t.Fatal("thin pane allocated a transmission snapshot")
		}
		for _, invalid := range []func(*gfx.MaterialDesc){
			func(m *gfx.MaterialDesc) { m.Params.Thickness = .1 },
			func(m *gfx.MaterialDesc) { m.Params.Absorption[0] = 1 },
			func(m *gfx.MaterialDesc) { m.Params.Clearcoat = .5 },
			func(m *gfx.MaterialDesc) { m.Params.GlassIOR = 0 },
			func(m *gfx.MaterialDesc) { m.Alpha = gfx.AlphaOpaque },
			func(m *gfx.MaterialDesc) { m.Features = []string{"THIN_GLASS", "UNLIT"} },
		} {
			bad := d
			invalid(&bad)
			if _, err := s.r.CreateMaterial(&bad); err == nil {
				t.Errorf("accepted incompatible thin glass parameters: %+v", bad)
			}
		}
	}
}

func TestParticlesAcrossGlass(t *testing.T) {
	s := newStage(t, 48, 48, Config{AntiAliasing: AAOff})
	if err := s.r.AddParticleShader("plain", plainSurface); err != nil {
		t.Fatal(err)
	}
	id, err := s.r.CreateMaterial(&gfx.MaterialDesc{Alpha: gfx.AlphaBlend, Features: []string{"UNLIT"}, Params: gfx.MaterialParams{BaseColor: mgl32.Vec4{1, 0, 0, .5}}})
	if err != nil {
		t.Fatal(err)
	}
	s.p.Instances = []gfx.Instance{{Mesh: s.mesh(testscene.CubeMesh()), Transform: mgl32.Translate3D(0, 0, -3).Mul4(mgl32.Scale3D(1, 1, .1)), Color: mgl32.Vec4{1, 1, 1, 1}, Material: id}}
	s.p.Looks = []gfx.ParticleLook{{Shader: gfx.ParticleShaderOf("plain")}}
	s.p.Billboards = []gfx.Billboard{
		{Position: mgl32.Vec3{0, 0, -2}, HalfSize: mgl32.Vec2{1, 1}, Color: mgl32.Vec4{0, 1, 0, .5}, Look: 1},
		{Position: mgl32.Vec3{0, 0, -4}, HalfSize: mgl32.Vec2{1, 1}, Color: mgl32.Vec4{0, 0, 1, 1}, Look: 1},
	}
	wantPixel(t, "behind and in front", s.draw(), 24, 24, mgl32.Vec3{.25, .5, .25})
	s.p.Billboards[1].Layer = 1
	wantPixel(t, "explicit overlay", s.draw(), 24, 24, mgl32.Vec3{0, 0, 1})
}
