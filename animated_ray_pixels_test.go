package render

import (
	"testing"

	"github.com/go-gl/mathgl/mgl32"

	"github.com/trogonengine/core/contracts/gfx"
	"github.com/trogonengine/render/testscene"
)

// The caster sits outside the visible centre. Only its joint moves, so a
// changing centre pixel requires traversal of the updated acceleration data.
func TestAnimatedRayShadowPixels(t *testing.T) {
	animatedShadow(t, newStage(t, 64, 64, Config{AntiAliasing: AAOff}), false)
}

func TestHardwareRayFallback(t *testing.T) {
	// Hide the optional extension even when running on a ray-capable GPU.
	s := newStage(t, 64, 64, Config{AntiAliasing: AAOff, HardwareRayQueries: true})
	s.r.dev = struct{ gfx.Device }{s.r.dev}
	animatedShadow(t, s, false)
	if !s.r.rt.native.unavailable {
		t.Fatal("renderer never checked the native device extension")
	}
}

func animatedShadow(t *testing.T, s *stage, hardware bool) {
	t.Helper()
	p := s.p
	p.Environment.RayTracing = true
	p.Sun = gfx.DirectionalLight{Color: mgl32.Vec3{1, 1, 1}, Direction: mgl32.Vec3{1, 0, -1}, Angle: -1, Shadows: true}
	wall := s.mesh(testscene.CubeMesh())
	caster := testscene.CubeMesh()
	caster.Skin = make([]gfx.Influence, len(caster.Vertices)/caster.Format.Floats())
	for i := range caster.Skin {
		caster.Skin[i].Weights[0] = 1
	}
	box := s.mesh(caster)
	pal, joints := p.AddPalette(1)
	white := mgl32.Vec4{1, 1, 1, 1}
	p.Instances = []gfx.Instance{
		{Mesh: wall, Transform: mgl32.Translate3D(0, 0, -6).Mul4(mgl32.Scale3D(5, 5, .1)), Color: white},
		{Mesh: box, Transform: mgl32.Translate3D(-2.9, 0, -3), Palette: pal, Color: white},
	}
	draw := func(x float32) uint8 {
		p.Frame++
		joints[0] = mgl32.Translate3D(x, 0, 0)
		c := s.draw().NRGBAAt(32, 32)
		if !s.r.views[0].rtOn {
			t.Fatal("compute ray tracing inactive")
		}
		if s.r.HardwareRayQueriesActive() != hardware {
			t.Fatalf("native traversal %t, expected %t", s.r.HardwareRayQueriesActive(), hardware)
		}
		return c.R
	}
	dark, lit, again := draw(0), draw(-5), draw(0)
	t.Logf("joint shadow %d -> %d -> %d", dark, lit, again)
	if hardware {
		if stats := s.r.RayBuildStats(); stats != (RayBuildStats{Refit: 1, Reused: 1}) {
			t.Fatalf("moving one joint should refit only its caster: %+v", stats)
		}
		prev := s.r.rt.native.group
		if draw(0) != again || s.r.rt.native.group != prev || !s.r.RayBuildStats().SceneReused {
			t.Fatal("unchanged pose rebuilt the native scene")
		}
		// Submit successive updates without a readback fence between
		// frames. Each refit can still be in use by the preceding frame.
		for i := range 31 {
			p.Frame++
			joints[0] = mgl32.Translate3D(-5*float32(1-i%2), 0, 0)
			if err := s.r.Render(p); err != nil {
				t.Fatal(err)
			}
			if stats := s.r.RayBuildStats(); stats != (RayBuildStats{Refit: 1, Reused: 1}) {
				t.Fatalf("queued pose %d: %+v", i, stats)
			}
		}
		if got := s.read().NRGBAAt(32, 32).R; got != lit {
			t.Fatalf("stale shadow after queued refits: got %d, want %d", got, lit)
		}
	}
	if int(lit)-int(dark) < 100 || again != dark {
		t.Fatalf("animated shadow %d -> %d -> %d", dark, lit, again)
	}
}
