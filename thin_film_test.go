package render_test

import (
	"image"
	"image/png"
	"math"
	"os"
	"path/filepath"
	"testing"

	"github.com/go-gl/mathgl/mgl32"

	"github.com/trogonengine/core/contracts/gfx"
	"github.com/trogonengine/render"
	"github.com/trogonengine/render/testscene"
)

// filmReference integrates the exact reflectance of a film on a flat base
// over the visible spectrum, for light along the normal. Everything here
// comes from the Fresnel equations and Wyman's 2013 fit of the CIE 1931
// observer, not from the shader's approximation.
func filmReference(ior, nm, f0 float64) mgl32.Vec3 {
	base := (1 + math.Sqrt(f0)) / (1 - math.Sqrt(f0))
	top, bottom := (1-ior)/(1+ior), (ior-base)/(ior+base)
	lobe := func(x, height, at, below, above float64) float64 {
		w := above
		if x < at {
			w = below
		}
		d := (x - at) / w
		return height * math.Exp(-d*d/2)
	}
	var xyz, white [3]float64
	mean, count := 0., 0.
	reflect := func(l float64) float64 {
		c := 2 * top * bottom * math.Cos(4*math.Pi*ior*nm/l)
		return (top*top + bottom*bottom + c) / (1 + top*top*bottom*bottom + c)
	}
	// The reflectance without interference: the grey part of the colour.
	for i := range 1000 {
		c := 2 * top * bottom * math.Cos(2*math.Pi*float64(i)/1000)
		mean += (top*top + bottom*bottom + c) / (1 + top*top*bottom*bottom + c)
		count++
	}
	mean /= count
	for l := 380.; l <= 780; l++ {
		eye := [3]float64{
			lobe(l, 1.056, 599.8, 37.9, 31) + lobe(l, .362, 442, 16, 26.7) + lobe(l, -.065, 501.1, 20.4, 26.2),
			lobe(l, .821, 568.8, 46.9, 40.5) + lobe(l, .286, 530.9, 16.3, 31.1),
			lobe(l, 1.217, 437, 11.8, 36) + lobe(l, .681, 459, 26, 13.8),
		}
		for k, e := range eye {
			xyz[k] += e * (reflect(l) - mean)
			white[k] += e
		}
	}
	x, y, z := xyz[0]/white[0], xyz[1]/white[1], xyz[2]/white[2]
	rgb := mgl32.Vec3{
		float32(mean + 3.2404542*x - 1.5371385*y - .4985314*z),
		float32(mean - .9692660*x + 1.8760108*y + .0415560*z),
		float32(mean + .0556434*x - .2040259*y + 1.0572252*z),
	}
	for k := range rgb {
		rgb[k] = min(max(rgb[k], 0), 1)
	}
	return rgb
}

type filmFixture struct {
	*impostorFixture
	quad, ball gfx.MeshID
}

func newFilmFixture(t *testing.T) *filmFixture {
	f := &filmFixture{impostorFixture: newImpostorFixture(t, render.Config{})}
	var err error
	if f.quad, err = f.r.CreateMesh(testscene.QuadMesh()); err != nil {
		t.Fatal(err)
	}
	if f.ball, err = f.r.CreateMesh(testscene.SphereMesh(32, 48)); err != nil {
		t.Fatal(err)
	}
	f.k.Sun.Direction, f.k.Sun.Shadows, f.k.Sun.Ambient = mgl32.Vec3{0, 0, 1}, false, .7 // light from behind: only the surroundings show
	return f
}

// front draws a mesh that fills the middle of the picture and faces the eye.
func (f *filmFixture) front(mesh gfx.MeshID, d gfx.MaterialDesc) *image.NRGBA {
	f.t.Helper()
	m, err := f.r.CreateMaterial(&d)
	if err != nil {
		f.t.Fatal(err)
	}
	v := &f.k.Views[0]
	v.View = mgl32.LookAtV(mgl32.Vec3{0, 0, 5}, mgl32.Vec3{}, mgl32.Vec3{0, 1, 0})
	v.Proj = mgl32.Mat4{1 / 1.2, 0, 0, 0, 0, 1 / 1.2, 0, 0, 0, 0, 1. / 30, 0, 0, 0, 1, 1}
	turn := mgl32.Ident4()
	if mesh == f.quad {
		turn = mgl32.HomogRotate3DX(math.Pi / 2) // it lies on the ground
	}
	return f.draw(gfx.Instance{Mesh: mesh, Material: m, Transform: turn, Color: mgl32.Vec4{1, 1, 1, 1}})
}

func metal(c mgl32.Vec3, o gfx.MaterialOptics) gfx.MaterialDesc {
	return gfx.MaterialDesc{Params: gfx.MaterialParams{BaseColor: c.Vec4(1), Metallic: 1, Roughness: .1, Optics: o}}
}

func at(m *image.NRGBA, x, y int) (c [3]int) {
	p := m.Pix[m.PixOffset(x, y):]
	return [3]int{int(p[0]), int(p[1]), int(p[2])}
}

func gap(a, b [3]int) int {
	return max(abs(a[0]-b[0]), abs(a[1]-b[1]), abs(a[2]-b[2]))
}

// A metal with a film must look like a metal tinted with the colour the
// spectrum gives.
func TestThinFilmColour(t *testing.T) {
	render.SideBySide(t)
	f := newFilmFixture(t)
	const c = impostorPixels / 2
	grey := mgl32.Vec3{.3, .3, .3}
	bare := at(f.front(f.quad, metal(grey, gfx.MaterialOptics{})), c, c)
	seen := map[[3]int]bool{}
	for _, nm := range []float32{0, 100, 200, 280, 350, 420, 500, 650, 900} {
		got := at(f.front(f.quad, metal(grey, gfx.MaterialOptics{Film: 1, FilmIOR: 1.5, FilmThickness: nm})), c, c)
		want := bare
		if nm > 0 {
			want = at(f.front(f.quad, metal(filmReference(1.5, float64(nm), .3), gfx.MaterialOptics{})), c, c)
		}
		t.Logf("%4.0f nm: %v, spectrum %v", nm, got, want)
		if gap(got, want) > 10 {
			t.Errorf("%g nm is %v, want %v", nm, got, want)
		}
		seen[got] = true
	}
	if len(seen) < 8 {
		t.Error("the thickness hardly changes the colour")
	}
	half := at(f.front(f.quad, metal(grey, gfx.MaterialOptics{Film: .5, FilmIOR: 1.5, FilmThickness: 350})), c, c)
	full := at(f.front(f.quad, metal(grey, gfx.MaterialOptics{Film: 1, FilmIOR: 1.5, FilmThickness: 350})), c, c)
	if gap(half, bare) == 0 || gap(half, bare) >= gap(full, bare) {
		t.Error("half a film gives", half, "between", bare, "and", full)
	}
}

// The colour changes with the angle on every kind of surface.
func TestThinFilmSurfaces(t *testing.T) {
	render.SideBySide(t)
	f := newFilmFixture(t)
	film := gfx.MaterialOptics{Film: 1, FilmIOR: 1.33, FilmThickness: 480}
	white := mgl32.Vec4{1, 1, 1, 1}
	bubble := gfx.MaterialDesc{Alpha: gfx.AlphaBlend, Features: []string{"THIN_GLASS"}, Params: gfx.MaterialParams{BaseColor: white, Roughness: .05, GlassIOR: 1}}
	// What a pane does not reflect it lets through, so clear glass in even
	// light shows no film. Black glass shows the reflection alone.
	glass := gfx.MaterialDesc{Alpha: gfx.AlphaBlend, Params: gfx.MaterialParams{BaseColor: mgl32.Vec4{0, 0, 0, 1}, Roughness: .05, GlassIOR: 1.5}}
	plastic := gfx.MaterialDesc{Params: gfx.MaterialParams{BaseColor: mgl32.Vec4{.02, .02, .02, 1}, Roughness: .1}}
	var strip []*image.NRGBA
	for _, c := range []struct {
		name string
		d    gfx.MaterialDesc
	}{{"metal", metal(mgl32.Vec3{.5, .5, .5}, gfx.MaterialOptics{})}, {"plastic", plastic}, {"glass", glass}, {"bubble", bubble}} {
		bare := f.front(f.ball, c.d)
		c.d.Params.Optics = film
		img := f.front(f.ball, c.d)
		strip = append(strip, img)
		spread := func(m *image.NRGBA) (most int) {
			first := 0
			for x := impostorPixels / 2; x < impostorPixels-14; x++ {
				p := at(m, x, impostorPixels/2)
				tint := p[0] - p[2]
				if x == impostorPixels/2 {
					first = tint
				}
				most = max(most, abs(tint-first))
			}
			return most
		}
		t.Logf("%s: hue changes by %d, bare %d", c.name, spread(img), spread(bare))
		if spread(bare) > 6 || spread(img) < 15 {
			t.Errorf("%s: hue changes by %d with a film and %d without", c.name, spread(img), spread(bare))
		}
	}
	if dir := os.Getenv("TROGON_IMPOSTOR_OUT"); dir != "" {
		out := image.NewNRGBA(image.Rect(0, 0, impostorPixels*len(strip), impostorPixels))
		for i, m := range strip {
			for y := range impostorPixels {
				copy(out.Pix[out.PixOffset(i*impostorPixels, y):], m.Pix[m.PixOffset(0, y):m.PixOffset(0, y)+4*impostorPixels])
			}
		}
		w, err := os.Create(filepath.Join(dir, "film.png"))
		if err != nil {
			t.Fatal(err)
		}
		defer w.Close()
		if err := png.Encode(w, out); err != nil {
			t.Fatal(err)
		}
	}
}
