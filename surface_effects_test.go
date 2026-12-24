package render

import (
	"math"
	"strings"
	"testing"

	"github.com/go-gl/mathgl/mgl32"
	"github.com/trogonengine/core/contracts/gfx"
)

// flakeStage is a floor of flakes under a sun, seen from above through a
// long lens, so that a step of the camera hardly turns its rays.
func flakeStage(t *testing.T, g *gfx.SurfaceGraph) (*lightStage, func(x, dist float32) []float32) {
	t.Helper()
	s := pictured(t)
	mat, err := s.r.CreateMaterial(&gfx.MaterialDesc{Label: "flakes", Surface: g, Params: gfx.MaterialParams{BaseColor: mgl32.Vec4{.5, .5, .5, 1}, Metallic: 1, Roughness: .6}})
	if err != nil {
		t.Fatal(err)
	}
	s.add(0, 0, 0, 40, 40).Material = mat
	s.p.Sun = gfx.DirectionalLight{Direction: mgl32.Vec3{.1, -1, .05}, Color: mgl32.Vec3{1, 1, 1}}
	s.p.Environment.Intensity = 0
	return s, func(x, dist float32) []float32 {
		t.Helper()
		v := &s.p.Views[0]
		v.Proj = gfx.PerspectiveReverseZ(.02, 1, .1)
		v.View = mgl32.LookAtV(mgl32.Vec3{x, dist, 0}, mgl32.Vec3{x, 0, 0}, mgl32.Vec3{0, 0, -1})
		s.draw(t)
		raw := make([]byte, 64*64*8)
		if err := s.r.dev.ReadTextureRegion(s.r.views[0].hdr, 64, 64, raw); err != nil {
			t.Fatal(err)
		}
		out := make([]float32, 64*64)
		for i := range out {
			out[i] = halfValue(raw[i*8+2:])
		}
		return out
	}
}

func meanAndSpread(px []float32) (mean, sd float64) {
	for _, v := range px {
		mean += float64(v) / float64(len(px))
	}
	for _, v := range px {
		sd += (float64(v) - mean) * (float64(v) - mean) / float64(len(px))
	}
	return mean, math.Sqrt(sd)
}

// The sparkles add up to the smooth highlight, whether a pixel holds a part
// of a flake or many.
func TestGlintsKeepEnergy(t *testing.T) {
	sideBySide(t)
	_, plain := flakeStage(t, &gfx.SurfaceGraph{Triplanar: true})
	_, flaky := flakeStage(t, &gfx.SurfaceGraph{Triplanar: true, Glints: &gfx.Glints{Density: 1e5, Size: .0005, Spread: .1}})
	prior := math.Inf(1)
	for _, dist := range []float32{20, 60, 180, 900} {
		want, flat := meanAndSpread(plain(0, dist))
		var got, sd float64
		const shots = 6
		for i := range shots {
			m, d := meanAndSpread(flaky(float32(i)*3, dist))
			got, sd = got+m/shots, sd+d/shots
		}
		t.Logf("%v m: smooth %.4f, flakes %.4f, spread %.4f", dist, want, got, sd/want)
		if math.Abs(got/want-1) > .1 {
			t.Errorf("from %v m the flakes give %.4f, the smooth lobe %.4f", dist, got, want)
		}
		if dist < 900 && sd < 20*flat || !(sd/want < prior) {
			t.Errorf("from %v m the flakes vary by %.4f, a smooth surface by %.4f", dist, sd, flat)
		}
		prior = sd / want
	}
}

// Flakes belong to the surface: they move with it across the pixels.
func TestGlintsStayOnSurface(t *testing.T) {
	_, flaky := flakeStage(t, &gfx.SurfaceGraph{Triplanar: true, Glints: &gfx.Glints{Density: 3e4, Spread: .1}})
	const dist = 100
	pixel := float32(2 * dist * math.Tan(.01) / 64)
	a, b := flaky(0, dist), flaky(5*pixel, dist)
	alike := func(shift int) float64 {
		var ab, aa, bb float64
		ma, _ := meanAndSpread(a)
		mb, _ := meanAndSpread(b)
		for y := range 64 {
			for x := shift; x < 64; x++ {
				p, q := float64(a[y*64+x])-ma, float64(b[y*64+x-shift])-mb
				ab, aa, bb = ab+p*q, aa+p*p, bb+q*q
			}
		}
		return ab / math.Sqrt(aa*bb)
	}
	if on, off := alike(5), alike(0); on < .8 || off > .3 {
		t.Errorf("after five pixels to the right the flakes match %.2f on the surface and %.2f on the screen", on, off)
	}
}

// A graph without an effect holds no code of it.
func TestSurfaceEffectsAreSeparate(t *testing.T) {
	plain, err := surfaceWGSL(&gfx.SurfaceGraph{UVScale: 2})
	if err != nil {
		t.Fatal(err)
	}
	for _, word := range []string{"glint", "GLINT", "surface_film", "interior"} {
		if strings.Contains(plain, word) {
			t.Errorf("an ordinary surface shader has %q", word)
		}
	}
	for name, s := range map[string]*gfx.SurfaceGraph{
		"no flakes":       {Glints: &gfx.Glints{}},
		"wide flakes":     {Glints: &gfx.Glints{Density: 1, Spread: 2}},
		"mask alone":      {Nodes: []gfx.PixelNode{{Op: "u"}}, Outputs: map[string]int{"glints": 1}},
		"room of no size": {Interior: &gfx.Interior{}},
	} {
		if s.Validate() == nil {
			t.Errorf("%s: no error", name)
		}
	}
}

// facadeStage is a wall of three by three rooms of 4 by 3 metres, and draws
// it from an eye position in linear light.
func facadeStage(t *testing.T, room gfx.Interior) (*lightStage, func(eye, at mgl32.Vec3) func(mgl32.Vec3) [3]float32) {
	t.Helper()
	s := pictured(t)
	id, err := s.r.CreateMesh(&gfx.MeshData{Label: "facade", Format: gfx.MeshPosNormalUVTangent, Indices: []uint32{0, 1, 2, 0, 2, 3}, Vertices: []float32{
		0, 0, 0, 0, 0, 1, 0, 3, 1, 0, 0, 1,
		12, 0, 0, 0, 0, 1, 3, 3, 1, 0, 0, 1,
		12, 9, 0, 0, 0, 1, 3, 0, 1, 0, 0, 1,
		0, 9, 0, 0, 0, 1, 0, 0, 1, 0, 0, 1,
	}})
	if err != nil {
		t.Fatal(err)
	}
	room.Size = mgl32.Vec3{4, 3, 5}
	if room.Window == (mgl32.Vec4{}) {
		room.Window = mgl32.Vec4{.02, .02, .98, .98}
	}
	mat, err := s.r.CreateMaterial(&gfx.MaterialDesc{Label: "facade", Surface: &gfx.SurfaceGraph{Interior: &room}, Params: gfx.MaterialParams{BaseColor: mgl32.Vec4{.5, .5, .5, 1}, Roughness: 1}})
	if err != nil {
		t.Fatal(err)
	}
	s.p.Instances = []gfx.Instance{{Mesh: id, Material: mat, Color: mgl32.Vec4{1, 1, 1, 1}, Transform: mgl32.Ident4()}}
	black := mgl32.Vec3{1e-5, 1e-5, 1e-5}
	s.p.Environment.Sky = gfx.Sky{Zenith: black, Horizon: black, Ground: black}
	return s, func(eye, at mgl32.Vec3) func(mgl32.Vec3) [3]float32 {
		t.Helper()
		v := &s.p.Views[0]
		v.Proj = gfx.PerspectiveReverseZ(.9, 1, .1)
		v.View = mgl32.LookAtV(eye, at, mgl32.Vec3{0, 1, 0})
		s.draw(t)
		raw := make([]byte, 64*64*8)
		if err := s.r.dev.ReadTextureRegion(s.r.views[0].hdr, 64, 64, raw); err != nil {
			t.Fatal(err)
		}
		vp := v.Proj.Mul4(v.View)
		return func(p mgl32.Vec3) (c [3]float32) {
			q := vp.Mul4x1(p.Vec4(1))
			x, y := int((q[0]/q[3]*.5+.5)*64), int((.5-q[1]/q[3]*.5)*64)
			if x < 0 || y < 0 || x > 63 || y > 63 {
				t.Fatalf("%v is not in the picture", p)
			}
			for i := range c {
				c[i] = halfValue(raw[(y*64+x)*8+2*i:])
			}
			return c
		}
	}
}

// outside reports whether a place is not in the picture.
func (s *lightStage) outside(p mgl32.Vec3) bool {
	q := s.p.Views[0].Proj.Mul4(s.p.Views[0].View).Mul4x1(p.Vec4(1))
	return q[3] <= 0 || max(q[0], -q[0], q[1], -q[1]) > .97*q[3]
}

func bright(c [3]float32) float32 { return max(c[0], c[1], c[2]) }

// The lamp of a room hangs 2.75 m behind the wall, from wherever one looks.
func TestInteriorParallax(t *testing.T) {
	s, look := facadeStage(t, gfx.Interior{Lit: 1, LitByDay: 1, Glow: 1})
	seen := 0
	for _, eye := range []mgl32.Vec3{{6, 4.5, 6}, {2, 3, 5}, {10.5, 7.5, 5}, {5, 1, 3}} {
		at := look(eye, mgl32.Vec3{6, 4.5, 0})
		for _, room := range [][2]float32{{1, 1}, {0, 1}, {2, 1}, {1, 2}, {1, 0}} {
			lamp := mgl32.Vec3{room[0]*4 + 2, room[1]*3 + 3 - .42, -2.75}
			// Where the ray to it crosses the wall, it must be in the room's own
			// window.
			k := eye[2] / (eye[2] - lamp[2])
			hole := eye.Add(lamp.Sub(eye).Mul(k))
			if x, y := hole[0]/4-room[0], hole[1]/3-room[1]; x < .06 || x > .94 || y < .06 || y > .94 {
				continue
			}
			off := lamp.Add(mgl32.Vec3{.9, -.5, 0})
			if s.outside(lamp) || s.outside(off) {
				continue
			}
			seen++
			on, beside := bright(at(lamp)), bright(at(off))
			if on < .9 || beside > .75*on {
				t.Errorf("from %v room %v has %.2f at its lamp and %.2f beside it", eye, room, on, beside)
			}
		}
	}
	if seen < 6 {
		t.Errorf("only %d lamps were in sight", seen)
	}
}

// Lamps go on in the dark, for the share of the rooms that Lit says, and no
// two rooms are the same.
func TestInteriorLamps(t *testing.T) {
	sideBySide(t)
	eye, middle := mgl32.Vec3{6, 4.5, 11}, mgl32.Vec3{6, 4.5, 0}
	rooms := func(s *lightStage, at func(mgl32.Vec3) [3]float32) (lit int, colours map[[3]int]bool) {
		colours = map[[3]int]bool{}
		for i := range 9 {
			c := at(mgl32.Vec3{float32(i%3)*4 + 1.2, float32(i/3)*3 + 1.9, 0})
			if bright(c) > .03 {
				lit++
			}
			colours[[3]int{int(c[0] * 20), int(c[1] * 20), int(c[2] * 20)}] = true
		}
		return lit, colours
	}
	s, look := facadeStage(t, gfx.Interior{Lit: 1, Glow: 1})
	night, colours := rooms(s, look(eye, middle))
	if night != 9 || len(colours) < 7 {
		t.Errorf("at night %d of 9 rooms are lit, in %d colours", night, len(colours))
	}
	s.p.Sun = gfx.DirectionalLight{Direction: mgl32.Vec3{0, -1, .2}, Color: mgl32.Vec3{1, 1, 1}}
	if day, _ := rooms(s, look(eye, middle)); day != 0 {
		t.Errorf("%d lamps are on by day", day)
	}
	s, look = facadeStage(t, gfx.Interior{Lit: .5, Glow: 1})
	if some, _ := rooms(s, look(eye, middle)); some < 2 || some > 7 {
		t.Errorf("%d of 9 rooms are lit, want about half", some)
	}
	was, _ := rooms(s, look(eye, middle))
	differ := false
	for i := range 4 { // other buildings
		s.p.Instances[0].Color = mgl32.Vec4{1 - float32(i+1)/60, 1, 1, 1}
		n, _ := rooms(s, look(eye, middle))
		differ = differ || n != was
	}
	if !differ {
		t.Error("buildings of other colours have the same rooms")
	}
}

// A graph varies the film's thickness: every place looks as a material of
// that thickness does.
func TestFilmThicknessMap(t *testing.T) {
	s := pictured(t)
	d := gfx.MaterialDesc{Label: "film", Params: gfx.MaterialParams{BaseColor: mgl32.Vec4{.02, .02, .02, 1}, Metallic: 1, Roughness: .4, Optics: gfx.MaterialOptics{Film: 1, FilmIOR: 1.5}}}
	graph := d
	graph.Surface = &gfx.SurfaceGraph{Outputs: map[string]int{"film_thickness": 5}, Nodes: []gfx.PixelNode{{Op: "u"}, {Op: "parameter", Value: 600}, {Op: "parameter", Value: 200}, {Op: "multiply", Inputs: []int{1, 2}}, {Op: "add", Inputs: []int{3, 4}}}}
	varied, err := s.r.CreateMaterial(&graph)
	if err != nil {
		t.Fatal(err)
	}
	in := s.add(0, 0, 0, 8, 8)
	in.Material = varied
	s.p.Sun = gfx.DirectionalLight{Direction: mgl32.Vec3{0, -1, 0}, Color: mgl32.Vec3{1, 1, 1}, Ambient: 1}
	got := s.draw(t)
	seen := map[[3]byte]bool{}
	for _, x := range []int{12, 22, 32, 42, 52} {
		// The plate spans u from 0 to 1 over 8 m, seen from 6 m.
		u := .5 + (float64(x)+.5-32)/32*6*math.Tan(.6)/8
		d.Params.Optics.FilmThickness = float32(200 + 600*u)
		even, err := s.r.CreateMaterial(&d)
		if err != nil {
			t.Fatal(err)
		}
		in.Material = even
		a, b := got(x, 32), s.draw(t)(x, 32)
		for c := range a {
			if e := int(a[c]) - int(b[c]); e < -3 || e > 3 {
				t.Errorf("at u %.2f the varied film is %v, an even one of %.0f nm %v", u, a, d.Params.Optics.FilmThickness, b)
				break
			}
		}
		seen[a] = true
	}
	if len(seen) < 4 {
		t.Errorf("the film shows %d colours", len(seen))
	}
}

// Every mix of the effects with the other features of a graph compiles.
func TestSurfaceEffectMixes(t *testing.T) {
	flakes := &gfx.Glints{Density: 1e4}
	nodes := []gfx.PixelNode{{Op: "u"}}
	for name, g := range map[string]*gfx.SurfaceGraph{
		"parallax":   {Parallax: .02, UVScale: 3, Detail: .3, Glints: flakes, Nodes: nodes, Outputs: map[string]int{"glints": 1}},
		"stochastic": {Stochastic: true, Triplanar: true, Glints: flakes, Nodes: nodes, Outputs: map[string]int{"film": 1}},
		"lightmap":   {DirectionalLightmap: true, Glints: flakes},
		"rooms":      {Interior: &gfx.Interior{Size: mgl32.Vec3{3, 3, 3}, Lit: 1, Glow: 1, Curtains: 1}, Glints: flakes, ToonSteps: 4, Outline: .1},
	} {
		s := pictured(t)
		mat, err := s.r.CreateMaterial(&gfx.MaterialDesc{Label: name, Surface: g, Params: gfx.MaterialParams{BaseColor: mgl32.Vec4{.5, .5, .5, 1}, Roughness: .5}})
		if err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		s.add(0, 0, 0, 8, 8).Material = mat
		s.p.Sun = gfx.DirectionalLight{Direction: mgl32.Vec3{0, -1, 0}, Color: mgl32.Vec3{1, 1, 1}, Ambient: 1}
		if c := s.draw(t)(32, 32); c == ([3]byte{}) {
			t.Errorf("%s draws nothing", name)
		}
	}
}
