package render

import (
	"bytes"
	"os"
	"testing"

	"github.com/go-gl/mathgl/mgl32"
	"github.com/trogonengine/core/contracts/gfx"
	"github.com/trogonengine/render/wgpu"
)

// The camera looks down at a white floor from below a small square
// canopy. Its shadow straddles the intersection of all four virtual
// pages. Only the light under test contributes to the red channel.
func TestVulkanVirtualShadowPixels(t *testing.T) {
	if testing.Short() || os.Getenv("GOD3_GFX_BACKEND") != "vulkan" {
		t.Skip("set GOD3_GFX_BACKEND=vulkan")
	}
	dev, err := wgpu.Open(wgpu.Config{Backend: gfx.BackendVulkan, NoFallback: true})
	if err != nil {
		t.Fatal(err)
	}
	defer func() {
		if err := dev.Close(); err != nil {
			t.Error(err)
		}
	}()
	for _, paged := range []bool{false, true} {
		mode := "fixed"
		if paged {
			mode = "paged"
		}
		t.Run(mode, func(t *testing.T) {
			r, err := New(dev, Config{VirtualShadows: paged, ShadowSize: 256, ProbeSize: 16, AntiAliasing: AAOff, NoBackgroundPrewarm: true})
			if err != nil {
				t.Fatal(err)
			}
			defer func() {
				if err := r.Close(); err != nil {
					t.Error(err)
				}
			}()
			plane, err := r.CreateMesh(&gfx.MeshData{Label: "plane", Vertices: []float32{
				-1, 0, 1, 0, 1, 0, 1, 0, 1, 0, 1, 0,
				1, 0, -1, 0, 1, 0, -1, 0, -1, 0, 1, 0,
			}, Indices: []uint32{0, 1, 2, 0, 2, 3, 0, 2, 1, 0, 3, 2}})
			if err != nil {
				t.Fatal(err)
			}
			if err := r.PrewarmBuiltins(); err != nil {
				t.Fatal(err)
			}

			t.Run("spot", func(t *testing.T) {
				checkVirtualShadowPixels(t, r, plane, gfx.LightSpot, 13)
			})
			t.Run("point", func(t *testing.T) {
				checkVirtualShadowPixels(t, r, plane, gfx.LightPoint, 3)
			})
		})
	}
}

func checkVirtualShadowPixels(t *testing.T, r *Renderer, plane gfx.MeshID, kind gfx.LightType, count int) {
	const size = 128
	red := func(img []byte, x, y int) int { return int(img[4*(y*size+x)]) }
	p := packet([]gfx.MeshID{plane}, 2)
	p.Sun = gfx.DirectionalLight{}
	p.Environment = gfx.Environment{NoBloom: true, NoAO: true, NoContactShadows: true}
	p.Instances[0].Transform = mgl32.Scale3D(4, 1, 4)
	p.Instances[1].Transform = mgl32.Translate3D(0, 6, 0).Mul4(mgl32.Scale3D(.34, 1, .34))
	v := &p.Views[0]
	v.Width, v.Height = size, size
	v.Proj = gfx.PerspectiveReverseZ(1, 1, .1)
	v.View = mgl32.LookAtV(mgl32.Vec3{0, 5, 0}, mgl32.Vec3{}, mgl32.Vec3{0, 0, -1})
	draw := func() []byte {
		t.Helper()
		p.Frame++
		if err := r.Render(p); err != nil {
			t.Fatal(err)
		}
		img := make([]byte, size*size*4)
		if err := r.ReadView(0, img); err != nil {
			t.Fatal(err)
		}
		return img
	}
	light := gfx.Light{
		Type: kind, Position: mgl32.Vec3{0, 8, 0}, Direction: mgl32.Vec3{0, -1, 0},
		Color: mgl32.Vec3{1, 0, 0}, Intensity: 80, Range: 16, Shadows: true, Radius: -1,
	}
	p.Lights = []gfx.Light{light}
	single := draw()
	blocked, lit := red(single, 64, 64), red(single, 12, 64)
	t.Logf("single blocked=%d lit=%d cache=%+v", blocked, lit, r.ShadowCacheStats())
	// Sample both sides of both page edges. Each point is well
	// inside or outside the penumbra, even on the coarsest pages.
	checkPages := func(img []byte) {
		t.Helper()
		for _, y := range []int{12, 63, 64, 115} {
			for _, x := range []int{12, 63, 64, 115} {
				inside := (x == 63 || x == 64) && (y == 63 || y == 64)
				if got := red(img, x, y); inside && got > 5 || !inside && got < 120 {
					t.Fatalf("shadow seam at %d,%d: red=%d, inside=%t", x, y, got, inside)
				}
			}
		}
	}
	checkPages(single)
	// Compare the penumbra on both sides of the vertical split. A
	// change of radius must affect filtering even with cached depths.
	p.Lights[0].Radius = .16
	soft := draw()
	checkPages(soft)
	width := func(img []byte, x int) int {
		n := 0
		for y := 0; y < size; y++ {
			if v := red(img, x, y); v > 20 && v < 210 {
				n++
			}
		}
		return n
	}
	for _, x := range []int{63, 64} {
		hardWidth, softWidth := width(single, x), width(soft, x)
		if softWidth <= hardWidth+3 {
			t.Fatalf("penumbra at column %d did not widen: %d -> %d", x, hardWidth, softWidth)
		}
	}
	// Brighter green lights take all twelve fixed slots.
	p.Lights = p.Lights[:0]
	for i := range count - 1 {
		extra := light
		extra.Position[0] = float32(i+1) * .1
		extra.Color = mgl32.Vec3{0, 1, 0}
		extra.Intensity = 160
		p.Lights = append(p.Lights, extra)
	}
	p.Lights = append(p.Lights, light)
	many := draw()
	s := r.Stats().Lights
	t.Logf("light %d blocked=%d lit=%d stats=%+v cache=%+v", count, red(many, 64, 64), red(many, 12, 64), s, r.ShadowCacheStats())
	if !r.cfg.VirtualShadows {
		if s.Shadowed != count-1 || s.ShadowOverflow != 1 || red(many, 64, 64) < 120 {
			t.Fatal("expected unshadowed last light")
		}
		return
	}
	pages := r.VirtualShadowStats()
	if s.Shadowed != count || s.ShadowOverflow != 0 || pages.FineFaces == 0 || pages.Pages > maxShadowPages {
		t.Fatal(s, pages)
	}
	if kind == gfx.LightSpot && pages.CoarseFaces == 0 {
		t.Fatal("thirteen full cones should require coarse pages", pages)
	}
	if !bytes.Equal(many, draw()) || r.ShadowCacheStats().Reused == 0 || r.ShadowCacheStats().Rendered != 0 {
		t.Fatal("stable shadow pages not reused", r.ShadowCacheStats())
	}
	checkPages(many)
	v.View = mgl32.LookAtV(mgl32.Vec3{.2, 5, 0}, mgl32.Vec3{.2, 0, 0}, mgl32.Vec3{0, 0, -1})
	moved := draw()
	if bytes.Equal(moved, many) || red(moved, 64, 64) > 5 || r.ShadowCacheStats().Reused == 0 {
		t.Fatal("camera motion failed to reuse pages", r.ShadowCacheStats())
	}
	// Shift the canopy into one quadrant. The camera looks down, so
	// +X and +Z should put the new shadow at the lower right. Return to
	// the single light to verify that retiring coarse pages keeps it there.
	p.Instances[1].Transform[12] = .5
	p.Instances[1].Transform[14] = .4
	checkMoved := func(img []byte) {
		t.Helper()
		if red(img, 64, 64) < 120 || red(img, 105, 99) > 5 || red(img, 105, 28) < 120 || red(img, 20, 99) < 120 {
			t.Fatal("misplaced caster shadow", red(img, 64, 64), red(img, 105, 99), red(img, 105, 28), red(img, 20, 99))
		}
	}
	checkMoved(draw())
	if r.ShadowCacheStats().Rendered == 0 {
		t.Fatal("caster change did not redraw any pages")
	}
	p.Lights = []gfx.Light{light}
	checkMoved(draw())
	if s := r.VirtualShadowStats(); s.FineFaces == 0 || s.CoarseFaces != 0 {
		t.Fatal("single light did not recover full detail", s)
	}
}
