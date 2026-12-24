package render

import (
	"math"
	"testing"

	"github.com/go-gl/mathgl/mgl32"
	"github.com/trogonengine/core/contracts/gfx"
)

// fuzzLine is one upright hair in front of the camera, as gfx.ShaderFuzz
// wants it.
func fuzzLine(x, z, radius, rank float32) *gfx.MeshData {
	m := &gfx.MeshData{Format: gfx.MeshPosNormalUVTangent, Indices: []uint32{0, 1, 3, 0, 3, 2}}
	for i, y := range [2]float32{-10, 10} {
		for _, side := range [2]float32{1, -1} {
			m.Vertices = append(m.Vertices, x, y, z, 0, 0, 1, float32(i), side*radius, 0, 1, 0, rank)
		}
	}
	return m
}

// A hair far thinner than a pixel darkens the picture by what it covers, and
// is left out once pixels are large.
func TestFuzzCoverage(t *testing.T) {
	const w, h = 96, 64
	fuzz := gfx.MaterialDesc{Label: "fuzz", Shader: gfx.ShaderFuzz, Alpha: gfx.AlphaBlend, DoubleSided: true, NoCastShadows: true,
		Params: gfx.MaterialParams{BaseColor: mgl32.Vec4{0, 0, 0, 1}, Roughness: .6}}
	s := newStage(t, w, h, Config{AntiAliasing: AAOff, NoBackgroundPrewarm: true})
	mat, err := s.r.CreateMaterial(&fuzz)
	if err != nil {
		t.Fatal(err)
	}
	p := s.p
	white := mgl32.Vec4{1, 1, 1, 1}
	quad := &gfx.MeshData{Format: gfx.MeshPosNormalUVTangentUV1Color}
	extraQuad(quad, 0, 0, mgl32.Vec2{}, mgl32.Vec2{}, white)
	wall := gfx.Instance{Mesh: s.mesh(standardOf(quad)), Color: white, Material: s.unlit(mgl32.Vec4{.5, .5, .5, 1}),
		Transform: mgl32.Translate3D(0, 0, -8).Mul4(mgl32.Scale3D(100, 100, 1))}
	// light is the linear light that a level of the picture shows.
	var light [256]float64
	for i := range 50001 {
		v := float32(i) / 50000
		light[shown(v)] = float64(v)
	}
	// taken is the light that a hair takes from the middle row where a pixel
	// has this size, in pixels of the background. The lens sets the size.
	taken := func(pixel, radius, rank float32) float64 {
		p.Views[0].Proj = gfx.PerspectiveReverseZ(float32(2*math.Atan(float64(pixel*h/4))), float32(w)/h, .1)
		sum := func() (v float64) {
			p.Frame++
			img := s.draw()
			for x := range w {
				v += light[img.NRGBAAt(x, h/2).G]
			}
			return v
		}
		p.Instances = []gfx.Instance{wall}
		empty := sum()
		p.Instances = []gfx.Instance{wall, {Mesh: s.mesh(fuzzLine(pixel*.3, -2, radius, rank)), Material: mat, Color: white, Transform: mgl32.Ident4()}}
		return (empty - sum()) / (empty / w)
	}
	thin, thick := taken(.0002, .00001, 0), taken(.0002, .00003, 0)
	t.Logf("hairs of a tenth and three tenths of a pixel take %.3f and %.3f", thin, thick)
	// Half way up, a hair has .65 of the width of its root.
	if math.Abs(thin-.065) > .02 || math.Abs(thick-.195) > .03 {
		t.Errorf("hairs of a tenth and three tenths of a pixel take %v and %v pixels of light", thin, thick)
	}
	if got := taken(.002, .00003, .9); got != 0 {
		t.Errorf("a hair that is left out takes %v", got)
	}
	if got := taken(.002, .00003, .01); got <= 0 {
		t.Error("a hair that stands for others is not drawn")
	}
	if got := taken(.02, .00003, 0); got != 0 {
		t.Errorf("fuzz far away takes %v", got)
	}
	for _, change := range []func(*gfx.MaterialDesc){
		func(d *gfx.MaterialDesc) { d.Alpha = gfx.AlphaOpaque }, func(d *gfx.MaterialDesc) { d.Params.GlassIOR = 1.5 }, func(d *gfx.MaterialDesc) { d.Features = []string{"UNLIT"} },
	} {
		d := fuzz
		change(&d)
		if _, err := s.r.CreateMaterial(&d); err == nil {
			t.Errorf("%+v is accepted", d)
		}
	}
}

// Down on a face moves with its joints and expressions.
func TestFuzzFollowsFace(t *testing.T) {
	const w, h = 96, 64
	s := newStage(t, w, h, Config{AntiAliasing: AAOff, NoBackgroundPrewarm: true})
	mat, err := s.r.CreateMaterial(&gfx.MaterialDesc{Label: "fuzz", Shader: gfx.ShaderFuzz, Alpha: gfx.AlphaBlend, DoubleSided: true, NoCastShadows: true,
		Params: gfx.MaterialParams{BaseColor: mgl32.Vec4{1, 1, 1, 1}, Roughness: .6}})
	if err != nil {
		t.Fatal(err)
	}
	const pixel = .0002
	p := s.p
	p.Views[0].Proj = gfx.PerspectiveReverseZ(float32(2*math.Atan(pixel*h/4)), float32(w)/h, .1)
	p.Sun = gfx.DirectionalLight{Direction: mgl32.Vec3{0, 0, -1}, Color: mgl32.Vec3{6, 6, 6}, Ambient: .5}
	hair := fuzzLine(0, -2, .00005, 0)
	target := gfx.MorphTarget{Vertices: []uint32{0, 1, 2, 3}}
	for range 4 {
		hair.Skin = append(hair.Skin, gfx.Influence{Weights: [4]float32{1}})
		target.Position = append(target.Position, [3]float32{20 * pixel, 0, 0})
	}
	hair.Morphs = []gfx.MorphTarget{target}
	mesh := s.mesh(hair)
	column := func() int {
		p.Frame++
		img, best := s.draw(), 0
		for x := range w {
			if luma([3]byte(img.Pix[img.PixOffset(x, h/2):])) > luma([3]byte(img.Pix[img.PixOffset(best, h/2):])) {
				best = x
			}
		}
		return best
	}
	palette, joints := p.AddPalette(1)
	joints[0] = mgl32.Ident4()
	p.Instances = []gfx.Instance{{Mesh: mesh, Material: mat, Color: mgl32.Vec4{1, 1, 1, 1}, Transform: mgl32.Ident4(), Palette: palette}}
	rest := column()
	joints[0] = mgl32.Translate3D(-10*pixel, 0, 0)
	turned := column()
	p.Instances[0].Morphs = p.AddMorphs([]float32{1})
	both := column()
	if d, e := turned-rest, both-turned; d < -11 || d > -9 || e < 19 || e > 21 {
		t.Errorf("the hair is at %d, with its joint at %d, and with a smile at %d", rest, turned, both)
	}
}
