package render

import (
	"math"
	"testing"

	"github.com/go-gl/mathgl/mgl32"
	"github.com/trogonengine/core/contracts/gfx"
	"github.com/trogonengine/render/testscene"
)

func TestCableMesh(t *testing.T) {
	a, b, c := mgl32.Vec3{}, mgl32.Vec3{1, 0, 0}, mgl32.Vec3{1, 1, 0}
	m, err := CableMesh(Cable{[]mgl32.Vec3{a, b, c}, .01}, Cable{[]mgl32.Vec3{c, a}, .02})
	if err != nil {
		t.Fatal(err)
	}
	if len(m.Vertices) != 12*gfx.MeshFullVertexFloats || len(m.Indices) != 18 {
		t.Fatal("incorrect cable topology")
	}
	center, half, _ := meshBounds(m)
	if !center.ApproxEqual(mgl32.Vec3{.5, .5, 0}) || !half.ApproxEqual(mgl32.Vec3{.52, .52, .02}) {
		t.Fatalf("wire radius missing from bounds: %v ± %v", center, half)
	}
	for _, idx := range m.Indices[12:] {
		if idx < 6 || idx > 9 {
			t.Fatal("connected separate cables")
		}
	}
	v := m.Vertices[2*gfx.MeshFullVertexFloats:]
	if math.Abs(float64(v[3])-math.Sqrt(.5)) > 1e-5 || v[4] != v[3] {
		t.Fatalf("joint tangent %v", v[3:6])
	}
	for _, bad := range []Cable{
		{[]mgl32.Vec3{a}, 1}, {[]mgl32.Vec3{a, b}, 0}, {[]mgl32.Vec3{a, b}, float32(math.Inf(1))},
		{[]mgl32.Vec3{a, a}, 1}, {[]mgl32.Vec3{b, c, b}, 1}, {[]mgl32.Vec3{a, {float32(math.NaN()), 0, 0}}, 1},
	} {
		if _, err := CableMesh(bad); err == nil {
			t.Errorf("accepted %v", bad)
		}
	}
}

func TestCableCoverage(t *testing.T) {
	const w, h = 96, 64
	s := newStage(t, w, h, Config{AntiAliasing: AAOff, NoBackgroundPrewarm: true})
	p := s.p
	unit := float32(4) / (w * p.Views[0].Proj[0])
	at := func(x, y float32) mgl32.Vec3 { return mgl32.Vec3{(x - w*.5) * unit, (h*.5 - y) * unit, -2} }
	var lines []Cable
	widths := []float32{.25, .5, .95, 1.6, 2.5}
	for i, d := range widths {
		row := float32(8 + 10*i)
		lines = append(lines, Cable{[]mgl32.Vec3{at(5, row), at(48, row), at(91, row)}, unit * d / 2})
	}
	m, err := CableMesh(lines...)
	if err != nil {
		t.Fatal(err)
	}
	mat, err := s.r.CreateCableMaterial(gfx.MaterialParams{BaseColor: mgl32.Vec4{0, 0, 0, 1}, Emissive: mgl32.Vec3{.5, 0, 0}, Roughness: .72})
	if err != nil {
		t.Fatal(err)
	}
	white := mgl32.Vec4{1, 1, 1, 1}
	p.Instances = []gfx.Instance{{Mesh: s.mesh(m), Material: mat, Color: white, Transform: mgl32.Ident4()}}
	var maxError float64
	for phase := range 8 {
		p.Frame++
		dy := float32(phase) * .125
		p.Views[0].View = mgl32.Translate3D(0, -dy*unit, 0)
		img := s.draw()
		for i, d := range widths {
			row := 8 + 10*i
			// Off axis, the ray crosses the wire at an angle and the
			// projected diameter grows by the reciprocal cosine.
			center := float32(row) + dy
			slope := (center - h*0.5) * unit * 0.5
			half := d * 0.5 * float32(math.Sqrt(1+float64(slope*slope)))
			for y := row - 3; y < row+4; y++ {
				overlap := max(0, min(float32(y+1), center+half)-max(float32(y), center-half))
				target := shown(.5 * overlap)
				for x := 12; x < 84; x++ {
					got := img.NRGBAAt(x, y).R
					if delta := math.Abs(float64(got) - float64(target)); delta > maxError {
						maxError = delta
						t.Logf("phase %.3f width %.3f (%d,%d) got %d want %d", dy, d, x, y, got, target)
					}
				}
			}
		}
	}
	if maxError > 3 {
		t.Errorf("cable edge error %.2f levels", maxError)
	}

	// A 45-degree strip through the optical centre cuts two triangles
	// out of each central pixel and one triangle into each neighbour.
	diagonal, err := CableMesh(Cable{[]mgl32.Vec3{at(20, 4), at(76, 60)}, .2 * unit})
	if err != nil {
		t.Fatal(err)
	}
	p.Instances[0].Mesh = s.mesh(diagonal)
	p.Views[0].View = mgl32.Ident4()
	quad := &gfx.MeshData{Format: gfx.MeshPosNormalUVTangentUV1Color}
	extraQuad(quad, 0, 0, mgl32.Vec2{}, mgl32.Vec2{}, white)
	p.Instances = append(p.Instances, gfx.Instance{
		Mesh: s.mesh(standardOf(quad)), Color: white, Material: s.unlit(mgl32.Vec4{0, 0, 0, 1}),
		Transform: mgl32.Translate3D(0, 0, -1).Mul4(mgl32.Scale3D(3*unit, 8*unit, 1)),
	})
	p.Frame++
	img := s.draw()
	const r = .2 * math.Sqrt2
	for x := 26; x < 70; x++ {
		for j, area := range []float32{r * r / 2, 2*r - r*r, r * r / 2} {
			if x >= 42 && x < 54 {
				area = 0 // behind the opaque panel
			}
			got, want := img.NRGBAAt(x, x-17+j).R, shown(.5*area)
			if math.Abs(float64(got)-float64(want)) > 3 {
				t.Fatalf("diagonal at x=%d sample %d got %d, want %d", x, j, got, want)
			}
		}
	}
}

// A single half-pixel line in front of bright and dim panels should keep
// contrast against the bright panel without crushing the dim half.
func TestCableBacklight(t *testing.T) {
	for _, optical := range []bool{false, true} {
		s := newStage(t, 64, 64, Config{AntiAliasing: AAOff, NoBackgroundPrewarm: true, OrderIndependentTransparency: optical})
		p := s.p
		unit := float32(4) / (64 * p.Views[0].Proj[0])
		line, err := CableMesh(Cable{
			Points: []mgl32.Vec3{{-28 * unit, .5 * unit, -2}, {28 * unit, .5 * unit, -2}},
			Radius: .25 * unit,
		})
		if err != nil {
			t.Fatal(err)
		}
		mat, err := s.r.CreateCableMaterial(gfx.MaterialParams{BaseColor: mgl32.Vec4{0, 0, 0, 1}, Roughness: 1})
		if err != nil {
			t.Fatal(err)
		}
		white := mgl32.Vec4{1, 1, 1, 1}
		quad := &gfx.MeshData{Format: gfx.MeshPosNormalUVTangentUV1Color}
		extraQuad(quad, 0, 0, mgl32.Vec2{}, mgl32.Vec2{}, white)
		mesh := s.mesh(standardOf(quad))
		panel := func(x, c float32) gfx.Instance {
			return gfx.Instance{Mesh: mesh, Material: s.unlit(mgl32.Vec4{c, c, c, 1}), Color: white,
				Transform: mgl32.Translate3D(x, 0, -4).Mul4(mgl32.Scale3D(3, 3, 1))}
		}
		p.Instances = []gfx.Instance{
			panel(-3, .1), panel(3, 1),
			{Mesh: s.mesh(line), Material: mat, Color: white, Transform: mgl32.Ident4()},
		}
		check := func() {
			t.Helper()
			p.Frame++
			img := s.draw()
			if (s.r.frame.OpticalBlend != 0) != optical {
				t.Fatalf("unexpected compositing path for optical=%v", optical)
			}
			wantPixel(t, "dim panel", img, 16, 31, mgl32.Vec3{.05, .05, .05})
			// Half coverage over white gives 1 / (1 + (1 + .3) / .3).
			wantPixel(t, "bright panel", img, 48, 31, mgl32.Vec3{.1875, .1875, .1875})
			wantPixel(t, "outside cable", img, 48, 30, mgl32.Vec3{1, 1, 1})
		}
		check()
		if s.r.dev.Caps().Backend != gfx.BackendSoftware {
			if err := s.r.SetAntiAliasing(AAMSAA4x); err != nil {
				t.Fatal(err)
			}
			check()
		}
	}
}

// The camera looks straight down. Light from the left casts the wire's
// shadow through the centre, far from the visible cable.
func TestCableShadows(t *testing.T) {
	sideBySide(t)
	for _, source := range []string{"sun", "spot", "point"} {
		t.Run(source, func(t *testing.T) {
			s := newStage(t, 128, 128, Config{AntiAliasing: AAOff, DisableRayTracing: true, NoBackgroundPrewarm: true, VirtualShadows: source != "sun", Cascades: 1})
			p := s.p
			white := mgl32.Vec4{1, 1, 1, 1}
			dir := mgl32.Vec3{1, -1, 0}.Normalize()
			if source == "sun" {
				p.Sun = gfx.DirectionalLight{Direction: dir, Color: white.Vec3(), Shadows: true, Angle: -1, ShadowDistance: 8}
			} else {
				p.Lights = []gfx.Light{{Type: gfx.LightSpot, Position: mgl32.Vec3{-3, 3, 0}, Direction: dir, Inner: .6, Outer: .85, Color: white.Vec3(), Intensity: 40, Range: 12, Shadows: true, Radius: -1}}
				if source == "point" {
					p.Lights[0].Type = gfx.LightPoint
				}
			}
			p.Views[0].View = mgl32.LookAtV(mgl32.Vec3{0, 5, 0}, mgl32.Vec3{}, mgl32.Vec3{0, 0, -1})
			wire, err := CableMesh(Cable{[]mgl32.Vec3{{0, 0, -1.7}, {0, 0, 1.7}}, .115})
			if err != nil {
				t.Fatal(err)
			}
			mat, err := s.r.CreateCableMaterial(gfx.MaterialParams{BaseColor: white, Roughness: .8})
			if err != nil {
				t.Fatal(err)
			}
			p.Instances = []gfx.Instance{
				{Mesh: s.mesh(testscene.QuadMesh()), Transform: mgl32.Scale3D(4, 1, 4), Color: white},
				{Mesh: s.mesh(wire), Material: mat, Color: white, Transform: mgl32.Translate3D(-1.5, 1.5, 0)},
			}
			read := func(x, alpha float32) int {
				t.Helper()
				p.Instances[1].Transform[12] = x
				p.Instances[1].Color[3] = alpha
				p.Frame++
				img := s.draw()
				total := 0
				for y := 44; y < 84; y++ {
					for x := 62; x < 66; x++ {
						total += int(img.NRGBAAt(x, y).R)
					}
				}
				return total / 160
			}
			clear := read(-1.5, 0)
			shadow := read(-1.5, 1)
			repeated := read(-1.5, 1)
			stats := s.r.ShadowCacheStats()
			moved := read(-2.2, 1)
			t.Logf("lit %d, shadow %d, repeated %d, moved %d, cache %+v", clear, shadow, repeated, moved, stats)
			if clear < 80 || shadow > clear-35 || repeated != shadow || moved != clear {
				t.Fatal("incorrect cable shadow or stale map")
			}
			if stats.Rendered != 0 || stats.Reused == 0 {
				t.Fatal("stationary cable invalidated its shadow")
			}
			if source != "sun" {
				return
			}
			// Move up the light ray until the entire cable is off camera.
			// It should still cast but no longer need a scene copy.
			p.Instances[1].Transform[13] = 5.5
			if read(-5.5, 1) > clear-35 {
				t.Fatal("offscreen caster lost its shadow")
			}
			for _, pass := range s.r.cmds.Passes {
				if pass.Label == "refraction" {
					t.Fatal("offscreen cable triggered a scene copy")
				}
			}
			// Harbor's 16 mm wire is substantially narrower than one
			// texel at this resolution. Check both sides of a texel edge.
			thin, err := CableMesh(Cable{[]mgl32.Vec3{{0, 0, -1.7}, {0, 0, 1.7}}, .008})
			if err != nil {
				t.Fatal(err)
			}
			p.Instances[1].Mesh = s.mesh(thin)
			p.Instances[1].Transform[13] = 1.5
			for _, offset := range []float32{-.02, 0, .02} {
				shade := read(-1.5+offset, 1)
				t.Logf("offset %.3f m, thin cable %d", offset, shade)
				if shade >= clear || shade <= shadow {
					t.Fatal("thin wire vanished or cast a solid stripe")
				}
			}
		})
	}
}

// A bright cable over the sea can be toggled independently of its direct
// view. Only the water below the projected cable should change.
func TestCableReflection(t *testing.T) {
	s := newStage(t, 192, 108, Config{AntiAliasing: AAOff, DisableRayTracing: true, NoBackgroundPrewarm: true})
	o, err := s.r.NewOcean(OceanConfig{ReflectionSize: 256, Radius: 80, Grid: 96, Amplitude: .05})
	if err != nil {
		t.Fatal(err)
	}
	defer o.Close()
	p := s.p
	p.Views[0].View = mgl32.LookAtV(mgl32.Vec3{0, 1.35, 0}, mgl32.Vec3{0, 0, -6}, mgl32.Vec3{0, 1, 0})
	wire, err := CableMesh(Cable{[]mgl32.Vec3{{-1.6, 1.3, -6}, {0, .9, -6}, {1.6, 1.3, -6}}, .022})
	if err != nil {
		t.Fatal(err)
	}
	white := mgl32.Vec4{1, 1, 1, 1}
	mat, err := s.r.CreateCableMaterial(gfx.MaterialParams{BaseColor: white, Emissive: mgl32.Vec3{8, 0, 0}, Roughness: .75})
	if err != nil {
		t.Fatal(err)
	}
	p.Instances = []gfx.Instance{{Mesh: s.mesh(wire), Material: mat, Color: white, Transform: mgl32.Ident4()}}
	if err := o.Append(p, OceanFrame{}); err != nil {
		t.Fatal(err)
	}
	before := s.draw()
	p.Instances[0].ReflectInWater = true
	p.Frame++
	after := s.draw()
	changed, outside := 0, 0
	for y := 0; y < 108; y++ {
		for x := 0; x < 192; x++ {
			if int(after.NRGBAAt(x, y).R)-int(before.NRGBAAt(x, y).R) > 15 {
				if y > 54 && x >= 62 && x < 130 {
					changed++
				} else {
					outside++
				}
			}
		}
	}
	t.Logf("reflection changed %d pixels on water, %d outside", changed, outside)
	if changed < 30 || outside != 0 {
		t.Fatal("missing or misplaced reflection")
	}
}
