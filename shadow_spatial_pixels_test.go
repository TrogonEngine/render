package render

import (
	"bytes"
	"os"
	"testing"

	"github.com/go-gl/mathgl/mgl32"
	"github.com/trogonengine/core/contracts/gfx"
	"github.com/trogonengine/render/testscene"
)

// The camera is below a moving box, so only its shadow can change the
// floor. At box height the cones are disjoint. Leaving one must erase
// its old shadow while keeping the other light's pages intact.
func TestVulkanShadowCacheSpatial(t *testing.T) {
	if testing.Short() || os.Getenv("GOD3_GFX_BACKEND") != "vulkan" {
		t.Skip("set GOD3_GFX_BACKEND=vulkan")
	}
	s := newStage(t, 128, 128, Config{VirtualShadows: true, AntiAliasing: AAOff, NoBackgroundPrewarm: true})
	p := s.p
	p.Views[0].View = mgl32.LookAtV(mgl32.Vec3{0, 5, 0}, mgl32.Vec3{}, mgl32.Vec3{0, 0, -1})
	mesh := s.mesh(testscene.CubeMesh())
	white := mgl32.Vec4{1, 1, 1, 1}
	p.Instances = []gfx.Instance{
		{Mesh: mesh, Color: white, Transform: mgl32.Translate3D(0, -.1, 0).Mul4(mgl32.Scale3D(3, .1, 3))},
		{Mesh: mesh, Color: white, Transform: mgl32.Translate3D(0, 6, 0).Mul4(mgl32.Scale3D(.13, .13, .13))},
	}
	const left, right = -1.45, 1.45
	for _, x := range []float32{left, right} {
		// Each light also has a stationary off-center shadow. Clearing
		// a cached page by mistake will disturb the reference pixels.
		at := mgl32.Translate3D(x, 6, .22).Mul4(mgl32.Scale3D(.05, .05, .05))
		p.Instances = append(p.Instances, gfx.Instance{Mesh: mesh, Color: white, Transform: at})
		p.Lights = append(p.Lights, gfx.Light{
			Type: gfx.LightSpot, Position: mgl32.Vec3{x, 8, 0}, Direction: mgl32.Vec3{0, -1, 0}, Outer: .19,
			Color: white.Vec3(), Intensity: 80, Range: 16, Shadows: true, Radius: -1,
		})
	}
	draw := func(x float32) []byte {
		p.Frame++
		p.Instances[1].Transform[12] = x
		return s.draw().Pix
	}
	steps := []struct {
		x        float32
		rendered int
	}{
		{left, 8}, {left, 0}, {0, 4}, {.1, 0}, {right, 4}, {left, 8},
	}
	var cached [][]byte
	for i, step := range steps {
		img := draw(step.x)
		cached = append(cached, img)
		if got := s.r.ShadowCacheStats(); got != (ShadowCacheStats{Rendered: step.rendered, Reused: 8 - step.rendered}) {
			t.Errorf("step %d at x=%g: %+v, want %d redraws", i, step.x, got, step.rendered)
		}
		for j, x := range []int{30, 98} {
			if v := img[(85*s.w+x)*4]; v > 5 {
				t.Fatalf("step %d: light %d lost its stationary shadow, red=%d", i, j, v)
			}
			red := img[(64*s.w+x)*4]
			blocked := step.x == p.Lights[j].Position[0]
			if blocked && red > 5 || !blocked && red < 120 {
				t.Fatalf("step %d: light %d red=%d, expected blocked=%t", i, j, red, blocked)
			}
		}
	}
	// Test a partial clear in a layer that also contains stationary
	// shadows. Move along Z to exercise the direct instance packing path.
	small := func(z float32) []byte {
		p.Instances[1].Transform = mgl32.Translate3D(left+.22, 6, z).Mul4(mgl32.Scale3D(.04, .04, .04))
		return draw(left + .22)
	}
	zs := []float32{-.22, -.14, .16}
	var partial [][]byte
	for i, z := range zs {
		partial = append(partial, small(z))
		if got := s.r.ShadowCacheStats().Rendered; got != []int{4, 1, 2}[i] {
			t.Fatalf("partial update %d redrew %d pages", i, got)
		}
		if i > 0 && bytes.Equal(partial[i-1], partial[i]) {
			t.Fatal("moving caster left the image unchanged")
		}
	}
	s.r.cfg.NoShadowCache = true
	for i, z := range zs {
		if !bytes.Equal(small(z), partial[i]) {
			t.Fatalf("partial update %d differs from full redraw", i)
		}
	}
	p.Instances[1].Transform = mgl32.Translate3D(0, 6, 0).Mul4(mgl32.Scale3D(.13, .13, .13))
	for i, step := range steps {
		if !bytes.Equal(cached[i], draw(step.x)) || s.r.ShadowCacheStats().Rendered != 8 {
			t.Fatalf("step %d at x=%g differs from uncached redraw", i, step.x)
		}
	}
}
