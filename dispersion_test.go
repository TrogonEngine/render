package render

import (
	"math"
	"os"
	"slices"
	"testing"

	"github.com/go-gl/mathgl/mgl32"
	"github.com/trogonengine/core/contracts/gfx"
	"github.com/trogonengine/render/testscene"
)

// A tilted slab in front of an edge between black and white.
func dispersionStage(t *testing.T, abbe float32) *stage {
	t.Helper()
	if os.Getenv("GOD3_GFX_BACKEND") != "vulkan" {
		t.Skip("requires Vulkan")
	}
	s := newStage(t, 192, 64, Config{DisableRayTracing: true, NoBackgroundPrewarm: true, AntiAliasing: AAOff})
	quad := s.mesh(testscene.QuadMesh())
	white := mgl32.Vec4{1, 1, 1, 1}
	pane := func(x, z, width, angle float32, mat gfx.MaterialID) gfx.Instance {
		return gfx.Instance{Mesh: quad, Material: mat, Color: white, Transform: mgl32.Translate3D(x, 0, z).Mul4(mgl32.HomogRotate3DY(angle)).Mul4(mgl32.HomogRotate3DX(math.Pi / 2)).Mul4(mgl32.Scale3D(width, 1, 9))}
	}
	s.p.Environment.Intensity = .00001
	s.p.Instances = []gfx.Instance{
		pane(-9, -6, 9, 0, s.unlit(mgl32.Vec4{0, 0, 0, 1})), pane(9, -6, 9, 0, s.unlit(mgl32.Vec4{.5, .5, .5, 1})),
		pane(0, -3, 6, .8, s.surface(gfx.MaterialParams{BaseColor: white, Roughness: .045, GlassIOR: 1.5, Thickness: 1.5, Optics: gfx.MaterialOptics{AbbeNumber: abbe}}))}
	return s
}

func TestRasterDispersion(t *testing.T) {
	s := dispersionStage(t, 6)
	plain := s.settle(3)
	picture := s.read()
	s.p.Environment.GlassDispersion = true
	split := s.settle(1)
	for range 400 {
		if !s.r.Settled(0).Incomplete {
			break
		}
		split = s.settle(1)
	}
	row := func(px []mgl32.Vec3, x int) (c mgl32.Vec3) {
		for y := 8; y < 56; y++ {
			c = c.Add(px[y*s.w+x].Mul(1. / 48))
		}
		return c
	}
	// Where the scene is the same in every direction nothing changes.
	for _, x := range []int{12, s.w - 12} {
		if a, b := row(plain, x), row(split, x); b.Sub(a).Len() > .01 {
			t.Errorf("column %d: %v with dispersion, %v without", x, b, a)
		}
	}
	// The edge appears at another place for each colour. Total light over
	// the row gives that place in pixels.
	var edge [2]mgl32.Vec3
	for i, px := range [][]mgl32.Vec3{plain, split} {
		for x := range s.w {
			edge[i] = edge[i].Add(row(px, x))
		}
		top := row(px, s.w-12)
		for k := range 3 {
			edge[i][k] = float32(s.w) - edge[i][k]/top[k]
		}
	}
	t.Log("edge by colour, fixed index", edge[0], "dispersed", edge[1])
	if g := edge[0]; math.Abs(float64(g[0]-g[2])) > .05 {
		t.Error("the fixed index shows colours")
	}
	// Slabs whose fixed index is the one of red and of blue light place
	// the edge where the dispersed picture has those colours.
	s.p.Environment.GlassDispersion = false
	pane := &s.p.Instances[2].Material
	glass := *pane
	at := func(nm float32) float32 {
		n := 1.5 + .5/6*(523655/(nm*nm)-1.5168)
		*pane = s.surface(gfx.MaterialParams{BaseColor: mgl32.Vec4{1, 1, 1, 1}, Roughness: .045, GlassIOR: n, Thickness: 1.5})
		px := s.settle(3)
		sum := float32(0)
		for x := range s.w {
			sum += row(px, x)[0]
		}
		return float32(s.w) - sum/row(px, s.w-12)[0]
	}
	red, blue := at(610), at(465)
	t.Log("fixed index of red and blue light", red, blue)
	if want, got := float64(blue-red), float64(edge[1][2]-edge[1][0]); math.Abs(got/want-1) > .25 {
		t.Errorf("red and blue are %.3f pixels apart, want %.3f", got, want)
	}
	*pane = glass
	s.p.Environment.GlassDispersion = false
	s.settle(2)
	if !slices.Equal(s.read().Pix, picture.Pix) {
		t.Error("turning dispersion off left a different picture")
	}
}

// Glass without an Abbe number keeps its picture.
func TestDispersionNeedsAbbe(t *testing.T) {
	s := dispersionStage(t, 0)
	s.settle(3)
	want := s.read()
	s.p.Environment.GlassDispersion = true
	s.settle(3)
	if !slices.Equal(s.read().Pix, want.Pix) {
		t.Error("clear glass changed")
	}
}
