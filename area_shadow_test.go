package render

import (
	"os"
	"testing"

	"github.com/go-gl/mathgl/mgl32"

	"github.com/trogonengine/core/contracts/gfx"
	"github.com/trogonengine/render/wgpu"
)

// areaShadowRenderer creates a renderer with a shadow map fine enough
// to tell penumbras apart, fixed or paged.
func areaShadowRenderer(t *testing.T, paged bool) *Renderer {
	t.Helper()
	backend := gfx.Backend(os.Getenv("GOD3_GFX_BACKEND"))
	if backend == "" {
		backend = gfx.BackendSoftware
	}
	dev, err := wgpu.Open(wgpu.Config{Backend: backend})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := dev.Close(); err != nil {
			t.Error(err)
		}
	})
	r, err := New(dev, Config{VirtualShadows: paged, ShadowSize: 512, ProbeSize: 16, AntiAliasing: AAOff, NoBackgroundPrewarm: true})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := r.Close(); err != nil {
			t.Error(err)
		}
	})
	if err := r.PrewarmBuiltins(); err != nil {
		t.Fatal(err)
	}
	return r
}

// areaShadowRow draws the floor of areaScene under a light 3 m up and 1.5
// m to the left, with a plane 1.5 m up over the left half (x < 0) that the
// camera sees as the image's left half. Its shadow's edge falls on the
// floor near x = 1.5 m, pixel 44 of the centre row, which it returns.
func areaShadowRow(t *testing.T, r *Renderer, floor, roof gfx.MeshID, l gfx.Light) []int {
	t.Helper()
	p := packet([]gfx.MeshID{floor, roof}, 2)
	p.Instances[0].Transform = mgl32.Translate3D(0, 0, 2)
	p.Instances[1].Transform = mgl32.Translate3D(-6, 1.5, 0)
	v := &p.Views[0]
	v.Width, v.Height = 64, 64
	v.Proj = gfx.PerspectiveReverseZ(1.2, 1, .1)
	v.View = mgl32.LookAtV(mgl32.Vec3{0, 6, 0}, mgl32.Vec3{}, mgl32.Vec3{0, 0, -1})
	p.Environment = gfx.Environment{NoBloom: true, NoAO: true, NoContactShadows: true}
	p.Sun = gfx.DirectionalLight{}
	p.Lights = []gfx.Light{l}
	at := softwareView(t, r, p)
	row := make([]int, 64)
	for x := range row {
		row[x] = luma(at(x, 32))
	}
	return row
}

// visibility draws a light with and without shadows and returns, along
// the centre row of the floor (from column 34), how much of its light
// each pixel gets.
func visibility(t *testing.T, r *Renderer, floor, roof gfx.MeshID, l gfx.Light) []float64 {
	t.Helper()
	shadowed := areaShadowRow(t, r, floor, roof, l)
	l.Shadows = false
	lit := areaShadowRow(t, r, floor, roof, l)
	v := make([]float64, 0, 30)
	for x := 34; x < 64; x++ {
		v = append(v, float64(shadowed[x])/float64(max(lit[x], 1)))
	}
	return v
}

// penumbraWidth counts the pixels partly in shadow.
func penumbraWidth(v []float64) int {
	n := 0
	for _, f := range v {
		if f > .1 && f < .9 {
			n++
		}
	}
	return n
}

// An area light's shadow falls where a point light's would and its
// penumbra widens with the light's size, in both shadow paths; a
// two-sided light shadows from its back too.
func TestAreaLightShadows(t *testing.T) {
	sideBySide(t)
	for _, paged := range []bool{false, true} {
		name := "fixed"
		if paged {
			name = "paged"
		}
		t.Run(name, func(t *testing.T) {
			r := areaShadowRenderer(t, paged)
			floor, err := r.CreateMesh(floorMesh())
			if err != nil {
				t.Fatal(err)
			}
			// 6 m by 11 m, both sides, its corner at the origin.
			roof, err := r.CreateMesh(&gfx.MeshData{Label: "roof", Vertices: []float32{
				0, 0, 3, 0, 1, 0, 6, 0, 3, 0, 1, 0, 6, 0, -8, 0, 1, 0, 0, 0, -8, 0, 1, 0,
			}, Indices: []uint32{0, 1, 2, 0, 2, 3, 0, 2, 1, 0, 3, 2}})
			if err != nil {
				t.Fatal(err)
			}
			light := gfx.Light{Type: gfx.LightDisc, Position: mgl32.Vec3{-1.5, 3, 0}, Direction: mgl32.Vec3{0, -1, 0},
				Color: mgl32.Vec3{1, 1, 1}, Intensity: 6, Range: 12, Width: .2, Shadows: true}
			small := visibility(t, r, floor, roof, light)
			ws := penumbraWidth(small)
			// Before the edge (pixel 44, index 10) it is dark, past it lit.
			if small[4] > .1 || small[18] < .9 {
				t.Fatalf("small light: no shadow edge near pixel 44: %.2f", small)
			}
			big := light
			big.Width = 1.6
			wide := visibility(t, r, floor, roof, big)
			t.Logf("penumbra: 0.2 m disc %d pixels, 1.6 m disc %d", ws, penumbraWidth(wide))
			if wb := penumbraWidth(wide); wb < ws+2 {
				t.Errorf("penumbra of a 0.2 m disc %d pixels, of a 1.6 m one %d\nsmall %.2f\nbig   %.2f", ws, wb, small, wide)
			}
			rect := big
			rect.Type, rect.Width, rect.Height = gfx.LightRect, 1.4, 1.4
			if wr := penumbraWidth(visibility(t, r, floor, roof, rect)); wr < ws+2 {
				t.Errorf("penumbra of a 1.4 m square %d pixels, of a 0.2 m disc %d", wr, ws)
			}
			back := light
			back.Direction, back.TwoSided = mgl32.Vec3{0, 1, 0}, true
			if v := visibility(t, r, floor, roof, back); v[4] > .1 || v[18] < .9 {
				t.Errorf("two-sided light facing away: %.2f", v)
			}
		})
	}
}

// An area light's shadow takes one face, two when it is two-sided, looking
// along its front from its centre out to its reach, softened by its size.
func TestAreaLightShadowFaces(t *testing.T) {
	l := gfx.Light{Type: gfx.LightRect, Position: mgl32.Vec3{1, 3, 0}, Direction: mgl32.Vec3{0, -1, 0},
		Intensity: 1, Color: mgl32.Vec3{1, 1, 1}, Range: 5, Width: 2, Height: .5, Shadows: true}
	for _, two := range []bool{false, true} {
		l.TwoSided = two
		var faces []mgl32.Mat4
		eachLightFace(&l, func(vp mgl32.Mat4, params mgl32.Vec4) {
			faces = append(faces, vp)
			if want := areaRadius(&l); params[3] != want {
				t.Errorf("radius %v, want %v", params[3], want)
			}
		})
		if len(faces) != slotsOf(&l) || len(faces) != 1+btoi(two) {
			t.Fatalf("two-sided %v: %d faces, %d slots", two, len(faces), slotsOf(&l))
		}
		// A point below the light is in the front face, one above in the
		// back face; the far plane is at the light's reach.
		for i, at := range []mgl32.Vec3{{1, 0, 0}, {1, 6, 0}}[:len(faces)] {
			c := faces[i].Mul4x1(at.Vec4(1))
			if c[3] <= 0 || abs32(c[0]/c[3]) > 1 || abs32(c[1]/c[3]) > 1 || c[2]/c[3] <= 0 || c[2]/c[3] > 1 {
				t.Errorf("two-sided %v: face %d does not see %v: %v", two, i, at, c)
			}
		}
	}
	if r := areaRadius(&gfx.Light{Type: gfx.LightDisc, Width: 2}); r != 1 {
		t.Errorf("disc radius %v", r)
	}
}

func btoi(b bool) int {
	if b {
		return 1
	}
	return 0
}
