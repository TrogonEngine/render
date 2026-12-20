package render

import (
	"bytes"
	"os"
	"testing"

	"github.com/go-gl/mathgl/mgl32"
	"github.com/trogonengine/core/contracts/gfx"
	"github.com/trogonengine/render/testscene"
)

// The moving caster stays above the camera. Its transform, palette index
// and active morph range never change, only the matrix and weight do.
// Each spot has a separate stationary shadow to detect an accidental clear.
func TestVulkanShadowCachePoses(t *testing.T) {
	if testing.Short() || os.Getenv("GOD3_GFX_BACKEND") != "vulkan" {
		t.Skip("set GOD3_GFX_BACKEND=vulkan")
	}
	s := newStage(t, 128, 128, Config{VirtualShadows: true, AntiAliasing: AAOff, NoBackgroundPrewarm: true})
	p := s.p
	p.Views[0].View = mgl32.LookAtV(mgl32.Vec3{0, 5, 0}, mgl32.Vec3{}, mgl32.Vec3{0, 0, -1})
	cube := s.mesh(testscene.CubeMesh())
	white := mgl32.Vec4{1, 1, 1, 1}
	p.Instances = []gfx.Instance{{Mesh: cube, Color: white, Transform: mgl32.Translate3D(0, -.1, 0).Mul4(mgl32.Scale3D(3, .1, 3))}}
	const left, right = -1.45, 1.45
	for _, x := range []float32{left, right} {
		p.Lights = append(p.Lights, gfx.Light{
			Type: gfx.LightSpot, Position: mgl32.Vec3{x, 8, 0}, Direction: mgl32.Vec3{0, -1, 0}, Outer: .19,
			Color: white.Vec3(), Intensity: 80, Range: 16, Shadows: true, Radius: -1,
		})
		at := mgl32.Translate3D(x, 6, .22).Mul4(mgl32.Scale3D(.05, .05, .05))
		p.Instances = append(p.Instances, gfx.Instance{Mesh: cube, Color: white, Transform: at})
	}
	m := testscene.CubeMesh()
	m.Skin = make([]gfx.Influence, len(m.Vertices)/m.Format.Floats())
	var slide gfx.MorphTarget
	for i := range m.Skin {
		m.Skin[i].Weights[0] = 1
		slide.Vertices = append(slide.Vertices, uint32(i))
		slide.Position = append(slide.Position, [3]float32{0, 0, 4})
	}
	m.Morphs = []gfx.MorphTarget{slide}
	pal, joints := p.AddPalette(1)
	at := mgl32.Translate3D(left+.21, 6, -.21).Mul4(mgl32.Scale3D(.032, .032, .032))
	p.Instances = append(p.Instances, gfx.Instance{Mesh: s.mesh(m), Color: white, Transform: at, Palette: pal, Morphs: p.AddMorphs([]float32{.125})})
	if err := s.r.PrewarmBuiltins(); err != nil {
		t.Fatal(err)
	}
	type pose struct {
		x, z, weight float32
		px, py       int // projected center of the moving shadow on the floor
	}
	steps := []pose{
		{0, 0, .125, 50, 46},
		{-3, 0, .125, 41, 46},   // joint only
		{-3, 0, .875, 41, 55},   // morph only
		{-3, 6, .875, 41, 73},   // joint crosses a page edge
		{-3, 6, -.875, 41, 52},  // weight crosses back
		{77.5, 0, .125, 78, 46}, // joint crosses to the other light
		{0, 0, .125, 50, 46},
		{-3, 5, 0, 41, 59},   // disable morphing
		{0, 0, .125, 50, 46}, // reactivate it
	}
	draw := func(v pose) []byte {
		p.Frame++
		joints[0] = mgl32.Translate3D(v.x, 0, v.z)
		p.Morphs[0].Weight = v.weight
		return s.draw().Pix
	}
	var cached [][]byte
	for i, v := range steps {
		img := draw(v)
		cached = append(cached, img)
		got := s.r.ShadowCacheStats()
		t.Logf("pose %d: %+v", i, got)
		if i >= 1 && (i <= 4 || i >= 7) && (got.Rendered == 0 || got.Reused < 4 || got.Rendered+got.Reused != 8) {
			t.Errorf("pose %d should preserve the other spotlight: %+v", i, got)
		}
		if img[4*(v.py*s.w+v.px)] > 5 || img[4*(85*s.w+30)] > 5 || img[4*(85*s.w+98)] > 5 {
			t.Fatalf("pose %d lost a moving or stationary shadow", i)
		}
		if i > 0 {
			prev := steps[i-1]
			if red := img[4*(prev.py*s.w+prev.px)]; red < 120 {
				t.Fatalf("pose %d left an old shadow, red=%d", i, red)
			}
		}
		if !bytes.Equal(img, draw(v)) || s.r.ShadowCacheStats().Reused != 8 {
			t.Fatalf("pose %d did not settle", i)
		}
	}
	s.r.cfg.NoShadowCache = true
	for i, v := range steps {
		if !bytes.Equal(cached[i], draw(v)) || s.r.ShadowCacheStats().Rendered != 8 {
			t.Fatalf("pose %d differs from a full redraw", i)
		}
	}
}
