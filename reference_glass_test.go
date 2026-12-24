package render

import (
	"encoding/binary"
	"math"
	"os"
	"testing"

	"github.com/go-gl/mathgl/mgl32"
	"github.com/trogonengine/core/contracts/gfx"
	"github.com/trogonengine/render/testscene"
)

func TestGlassCoverageRecord(t *testing.T) {
	p := gfx.MaterialParams{GlassIOR: 1.5, Thickness: 3, Absorption: mgl32.Vec3{1, 2, 3},
		Optics: gfx.MaterialOptics{SolidGlass: true, AbbeNumber: 50, Transmission: .5, PackedGlass: true}}
	k := coverageKey{threshold: -1, glass: newRayGlass(p)}
	plain := coverageKey{threshold: -1}
	c := rayCoverage{keys: []coverageKey{k, plain, k}, active: map[coverageKey]uint32{k: 0, plain: 0}}
	const size = 4 + 2*48 + 7*4
	if c.pack(nil, size-1) || !c.pack(nil, size) || len(c.data) != size {
		t.Fatal("glass coverage budget")
	}
	word := func(h coverageKey, i int) uint32 { return binary.LittleEndian.Uint32(c.data[4*(int(c.active[h])+i):]) }
	if word(plain, 6) != 0 || word(k, 6) != 0x60000000 {
		t.Fatal("incorrect glass flags")
	}
	for i, v := range []float32{1.5, .01, -1, .5, 1, 2, 3} {
		if math.Float32frombits(word(k, i+12)) != v {
			t.Fatal("glass word", i)
		}
	}
}

func TestReferenceGlassAbsorption(t *testing.T) {
	if testing.Short() || !gfx.Backend(os.Getenv("GOD3_GFX_BACKEND")).DesktopCompute() {
		t.Skip("desktop GPU")
	}
	s := newStage(t, 17, 17, Config{AntiAliasing: AAOff, NoBackgroundPrewarm: true, HardwareRayQueries: true})
	white := mgl32.Vec4{1, 1, 1, 1}
	cube, quad := s.mesh(testscene.CubeMesh()), s.mesh(testscene.QuadMesh())
	panel := mgl32.Translate3D(0, 0, -2).Mul4(mgl32.HomogRotate3DX(math.Pi / 2))
	emitter := s.surface(gfx.MaterialParams{BaseColor: white, Emissive: white.Vec3()})
	p := s.p
	p.Instances = []gfx.Instance{
		{Mesh: quad, Color: white, Transform: panel},
		{Mesh: cube, Color: white, Transform: mgl32.Translate3D(0, 0, -6).Mul4(mgl32.Scale3D(4, 4, .1)), Material: emitter},
	}
	// Equal IOR eliminates Fresnel noise. At normal incidence sigma=ln(2)
	// halves the radiance per metre. The closed cube is two metres deep.
	glass := gfx.MaterialParams{BaseColor: white, GlassIOR: 1, Thickness: 1, Absorption: mgl32.Vec3{math.Ln2, 0, 2 * math.Ln2}}
	trace := func(bounces int) ReferencePixel {
		t.Helper()
		p.Frame++
		f, err := s.r.TraceReference(t.Context(), p, ReferenceSettings{Samples: 1, Bounces: bounces})
		if err != nil {
			t.Fatal(err)
		}
		return f.Pixels[8*17+8]
	}
	p.Instances[0].Material = s.surface(glass)
	a := trace(2)
	p.Instances[0].Mesh = cube
	p.Instances[0].Transform = mgl32.Translate3D(0, 0, -3)
	glass.Optics.SolidGlass = true
	p.Instances[0].Material = s.surface(glass)
	b := trace(3)
	t.Log("native", s.r.HardwareRayQueriesActive(), "sheet", a.Beauty(), "solid", b.Beauty())
	if a.Beauty().Sub(mgl32.Vec3{.5, 1, .25}).Len() > .002 || b.Beauty().Sub(mgl32.Vec3{.25, 1, .0625}).Len() > .002 || a.Object != 2 || b.Object != a.Object || mgl32.Abs(a.Depth-b.Depth) > .00001 {
		t.Fatal("absorption or centre-ray guides", a, b)
	}
	if short := trace(2); short.Beauty().LenSqr() != 0 {
		t.Fatal("skipped a glass interface", short)
	}

	// The eye starts inside glass, facing an exit at 45 degrees.
	// At IOR 1.6 the ray must reflect and miss the white panel.
	p.Instances[0].Transform = mgl32.Translate3D(0, 0, 1).Mul4(mgl32.HomogRotate3DY(math.Pi / 4)).Mul4(mgl32.Scale3D(6, 6, 1.5))
	glass.Absorption = mgl32.Vec3{}
	p.Instances[0].Material = s.surface(glass)
	clear := trace(2).Beauty()
	glass.GlassIOR = 1.6
	p.Instances[0].Material = s.surface(glass)
	if blocked := trace(2).Beauty(); clear.Sub(white.Vec3()).Len() > .001 || blocked.LenSqr() != 0 {
		t.Fatal("total internal reflection", clear, blocked)
	}
}

func TestReferenceGlassShadows(t *testing.T) {
	if testing.Short() || !gfx.Backend(os.Getenv("GOD3_GFX_BACKEND")).DesktopCompute() {
		t.Skip("desktop GPU")
	}
	s := newStage(t, 17, 17, Config{AntiAliasing: AAOff, NoBackgroundPrewarm: true, HardwareRayQueries: true})
	p := s.p
	white := mgl32.Vec4{1, 1, 1, 1}
	// At 45 degrees, travelling through a slab sqrt(1/2) metres
	// thick gives an optical path of one metre for index-matched glass.
	filter := s.surface(gfx.MaterialParams{BaseColor: white, GlassIOR: 1, Thickness: math.Sqrt2 / 2, Absorption: mgl32.Vec3{math.Ln2, 0, 2 * math.Ln2}})
	p.Instances = []gfx.Instance{
		{Mesh: s.mesh(testscene.CubeMesh()), Color: white, Transform: mgl32.Translate3D(0, 0, -6).Mul4(mgl32.Scale3D(4, 4, .1))},
		{Mesh: s.mesh(testscene.QuadMesh()), Color: white, Material: filter, Transform: mgl32.Translate3D(-2.9, 0, -3).Mul4(mgl32.HomogRotate3DX(math.Pi / 2))},
	}
	pane := p.Instances[1]
	slab := gfx.Instance{
		Mesh: p.Instances[0].Mesh, Color: white,
		Material:  s.surface(gfx.MaterialParams{BaseColor: white, GlassIOR: 1.5, Optics: gfx.MaterialOptics{SolidGlass: true}}),
		Transform: mgl32.Translate3D(-2.9, 0, -3).Mul4(mgl32.Scale3D(1, 1, .25)),
	}
	direct := func(filter gfx.Instance) mgl32.Vec3 {
		t.Helper()
		p.Instances[1] = filter
		p.Frame++
		f, err := s.r.TraceReference(t.Context(), p, ReferenceSettings{Samples: 1, Bounces: 1})
		if err != nil {
			t.Fatal(err)
		}
		return f.Pixels[8*17+8].Direct
	}
	for _, local := range []bool{false, true} {
		if local {
			p.Sun = gfx.DirectionalLight{}
			p.Lights = []gfx.Light{{Position: mgl32.Vec3{-6, 0, .1}, Color: white.Vec3(), Intensity: 80, Range: 15, Shadows: true}}
		} else {
			p.Sun = gfx.DirectionalLight{Color: white.Vec3(), Direction: mgl32.Vec3{1, 0, -1}, Angle: -1, Shadows: true}
		}
		c := direct(pane)
		if c[1] < .05 || c.Mul(1/c[1]).Sub(mgl32.Vec3{.5, 1, .25}).Len() > .005 {
			t.Fatal("glass shadow", c)
		}
		// At 45 degrees in air the internal angle is 28.1 degrees.
		// Both faces transmit 1 - 0.05024, including the exit face.
		ratio := direct(slab).Mul(1 / c[1])
		t.Log("local", local, "transmitted", c, "slab fraction", ratio)
		if ratio.Sub(white.Vec3().Mul(.90204)).Len() > .005 {
			t.Fatal("oblique glass shadow", ratio)
		}
	}
}

func TestSpectralPrism(t *testing.T) {
	if testing.Short() || !gfx.Backend(os.Getenv("GOD3_GFX_BACKEND")).DesktopCompute() {
		t.Skip("desktop GPU")
	}
	const w, h = 128, 12
	s := newStage(t, w, h, Config{AntiAliasing: AAOff, NoBackgroundPrewarm: true, HardwareRayQueries: true})
	p := s.p
	p.Views[0].Proj = gfx.PerspectiveReverseZ(.05, float32(w)/h, .1)
	white := mgl32.Vec4{1, 1, 1, 1}
	emitter := s.surface(gfx.MaterialParams{BaseColor: white, Emissive: white.Vec3()})
	// Place a white slit along the centre ray's Snell direction at n=1.5.
	angle := math.Atan(.6)
	x := float32(-5.4 * math.Tan(math.Asin(1.5*math.Sin(angle))-angle))
	p.Instances = []gfx.Instance{
		{Mesh: s.mesh(testscene.PrismMesh()), Color: white, Transform: mgl32.Translate3D(0, 0, -2)},
		{Mesh: s.mesh(testscene.QuadMesh()), Color: white, Material: emitter, Transform: mgl32.Translate3D(x, 0, -8).Mul4(mgl32.HomogRotate3DX(math.Pi / 2)).Mul4(mgl32.Scale3D(.04, 1, 2))},
	}
	trace := func(abbe float32, spectral bool) mgl32.Vec3 {
		t.Helper()
		glass := gfx.MaterialParams{BaseColor: white, GlassIOR: 1.5, Optics: gfx.MaterialOptics{SolidGlass: true, AbbeNumber: abbe}}
		p.Instances[0].Material = s.surface(glass)
		p.Frame++
		f, err := s.r.TraceReference(t.Context(), p, ReferenceSettings{Spectral: spectral, Samples: 64, Bounces: 3, Seed: 83})
		if err != nil {
			t.Fatal(err)
		}
		var sum, pos mgl32.Vec3
		for i, px := range f.Pixels {
			c := px.Beauty()
			if !finite(c[:]...) {
				t.Fatal("non-finite radiance", i)
			}
			sum = sum.Add(c)
			pos = pos.Add(c.Mul(float32(i%w) + .5))
		}
		for j := range sum {
			if sum[j] < 3 {
				t.Fatal("lost transmitted energy", sum)
			}
			pos[j] /= sum[j]
		}
		t.Log("spectral", spectral, "Vd", abbe, "RGB centroid", pos, "energy", sum)
		return pos
	}
	rgb, clear, split := trace(10, false), trace(0, true), trace(10, true)
	// Snell projection of the slit through both faces at 600, 540 and
	// 460 nm. The integrated channels span more than one band, so allow
	// a pixel around each corresponding monochromatic prediction.
	want := mgl32.Vec3{63.64, 65.63, 69.61}
	if rgb.Sub(mgl32.Vec3{64, 64, 64}).Len() > 1 || clear.Sub(rgb).Len() > 1 || split.Sub(want).Len() > 1 || !(split[0] < split[1] && split[1] < split[2]) {
		t.Fatal("unexpected prism dispersion")
	}
}
