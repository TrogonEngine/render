package render

import (
	"math"
	"testing"

	"github.com/go-gl/mathgl/mgl32"
	"github.com/trogonengine/core/contracts/gfx"
	"github.com/trogonengine/render/testscene"
)

// Bounced light from probes must have its true ratio to direct light, from
// a lamp and from the sun, with either kind of ambient occlusion on.
func TestProbeLightReference(t *testing.T) {
	for _, mode := range []string{"lamp", "lamp rays", "sun"} {
		t.Run(mode, func(t *testing.T) {
			s := newIndirectStage(t, 120, 90, Config{NoBackgroundPrewarm: true, AntiAliasing: AAOff, RetainGISources: true})
			indirectRoom(s)
			p := s.p
			p.Environment.NoAO = false
			if mode == "sun" {
				// Let it in through an open ceiling.
				p.Lights = nil
				p.Instances = append(p.Instances[:1], p.Instances[2:]...)
				p.Sun = gfx.DirectionalLight{Direction: mgl32.Vec3{.3, -1, -.2}.Normalize(), Color: mgl32.Vec3{1, 1, 1}}
			}
			ref, err := s.r.TraceReference(t.Context(), p, ReferenceSettings{Samples: 64, Bounces: 8, Seed: 3})
			if err != nil {
				t.Fatal(err)
			}
			var want mgl32.Vec3
			for _, px := range ref.Pixels {
				// The raster passes leave 1/pi out of diffuse light.
				want = want.Add(px.Indirect.Mul(math.Pi / float32(len(ref.Pixels))))
			}
			p.Environment.RayTracing = mode == "lamp rays"
			direct := meanColor(s.settle(3))
			res := [3]int{8, 8, 12}
			p.Environment.Irradiance = &gfx.IrradianceVolume{Min: mgl32.Vec3{-1.98, -1.98, -6.88}, Max: mgl32.Vec3{1.98, 1.98, .88},
				Res: res, SH: make([][4][3]float32, res[0]*res[1]*res[2])}
			if err := s.r.SetDynamicGI(GIConfig{Enabled: true, Quality: "high", Rays: 256, Bounces: 8, ProbeBudget: 1000}); err != nil {
				t.Fatal(err)
			}
			got := meanColor(s.settle(20)).Sub(direct)
			t.Logf("probes %v, reference %v", got, want)
			for c := range 3 {
				if math.Abs(float64(got[c]/want[c]-1)) > .15 {
					t.Errorf("channel %d: %v, reference %v", c, got[c], want[c])
				}
			}
		})
	}
}

// Occlusion rays leave no blotches: along a wall that meets another it
// only grows lighter, and it is the same all along the corner.
func TestRayOcclusionSmooth(t *testing.T) {
	s := newIndirectStage(t, 160, 120, Config{NoBackgroundPrewarm: true, AntiAliasing: AAOff})
	p := s.p
	cube := s.mesh(testscene.CubeMesh())
	white := mgl32.Vec4{1, 1, 1, 1}
	p.Instances = []gfx.Instance{
		{Mesh: cube, Color: white, Transform: mgl32.Translate3D(0, 0, -5).Mul4(mgl32.Scale3D(20, 20, .1))},
		{Mesh: cube, Color: white, Transform: mgl32.Translate3D(0, -1.6, 0).Mul4(mgl32.Scale3D(20, .1, 20))},
	}
	p.Environment.RayTracing = true
	p.Environment.Sky = gfx.Sky{Zenith: mgl32.Vec3{1, 1, 1}, Horizon: mgl32.Vec3{1, 1, 1}, Ground: mgl32.Vec3{1, 1, 1}}
	px := s.settle(3)
	at := func(x, y int) float32 { return px[y*s.w+x][1] }
	corner := 0
	for y := 1; y < s.h; y++ {
		if at(80, y) < at(80, corner) {
			corner = y
		}
	}
	if corner < 40 || corner > 110 || at(80, corner) > .85*at(80, 5) {
		t.Fatalf("no occlusion in the corner: %v at %d, %v above", at(80, corner), corner, at(80, 5))
	}
	for y := 10; y < corner-2; y++ {
		low, high := at(40, y), at(40, y)
		for x := 40; x < 120; x++ {
			low, high = min(low, at(x, y)), max(high, at(x, y))
		}
		if high-low > .03*high {
			t.Errorf("row %d: %v to %v", y, low, high)
		}
		if at(80, y+1) > 1.03*at(80, y) {
			t.Errorf("row %d: %v, then %v nearer the corner", y, at(80, y), at(80, y+1))
		}
	}
}

// ballRoom is a closed white room with a ball resting on a block. The
// probe grid is coarse enough that every probe near the contact is inside
// the ball or the block.
func ballRoom(s *stage) {
	p := s.p
	cube, ball := s.mesh(testscene.CubeMesh()), s.mesh(testscene.SphereMesh(24, 32))
	white := mgl32.Vec4{.8, .8, .8, 1}
	box := func(center, half mgl32.Vec3) {
		p.Instances = append(p.Instances, gfx.Instance{Mesh: cube, Color: white,
			Transform: mgl32.Translate3D(center[0], center[1], center[2]).Mul4(mgl32.Scale3D(half[0], half[1], half[2]))})
	}
	p.Instances = []gfx.Instance{{Mesh: ball, Color: white, Transform: mgl32.Translate3D(0, 1.36, 0)}}
	box(mgl32.Vec3{0, .18, 0}, mgl32.Vec3{1, .18, 1})
	box(mgl32.Vec3{-2.8, 2, 0}, mgl32.Vec3{.05, 2, 2.5})
	box(mgl32.Vec3{2.8, 2, 0}, mgl32.Vec3{.05, 2, 2.5})
	box(mgl32.Vec3{0, 2, -2.55}, mgl32.Vec3{2.75, 2, .05})
	box(mgl32.Vec3{0, -.05, 0}, mgl32.Vec3{2.75, .05, 2.5})
	box(mgl32.Vec3{0, 4.05, 0}, mgl32.Vec3{2.75, .05, 2.5})
	p.Views[0].View = mgl32.LookAtV(mgl32.Vec3{0, 1.2, 4.5}, mgl32.Vec3{0, .4, 0}, mgl32.Vec3{0, 1, 0})
	p.Views[0].Proj = gfx.PerspectiveReverseZ(.5, float32(s.w)/float32(s.h), .1)
	p.Environment = gfx.Environment{NoBloom: true, NoAO: true, Intensity: .00001, Exposure: 1}
	p.Lights = []gfx.Light{{Position: mgl32.Vec3{-1.9, 2.7, 1.55}, Intensity: 4, Color: mgl32.Vec3{1, 1, 1}, Range: 8, Shadows: true}}
}

// probesOver lights the stage with converged probes on a grid of res.
func (s *stage) probesOver(lo, hi mgl32.Vec3, res [3]int, rays int) []mgl32.Vec3 {
	s.t.Helper()
	s.p.Environment.Irradiance = &gfx.IrradianceVolume{Min: lo, Max: hi, Res: res, SH: make([][4][3]float32, res[0]*res[1]*res[2])}
	if err := s.r.SetDynamicGI(GIConfig{Enabled: true, Quality: "high", Rays: rays, Bounces: 4, ProbeBudget: 1000}); err != nil {
		s.t.Fatal(err)
	}
	return s.converge()
}

// converge draws until the probes have finished every sweep.
func (s *stage) converge() []mgl32.Vec3 {
	s.t.Helper()
	for range 2000 {
		px := s.settle(5)
		if left, on := s.r.GIProgress(); on && left == 0 {
			return px
		}
	}
	s.t.Fatal("the probes did not settle")
	return nil
}

// The shadow under a ball is dim and soft. It is not a black patch in the
// shape of the grid.
func TestProbeShadowUnderBall(t *testing.T) {
	s := newIndirectStage(t, 160, 120, Config{NoBackgroundPrewarm: true, AntiAliasing: AAOff, RetainGISources: true})
	ballRoom(s)
	direct := s.settle(3)
	ref, err := s.r.TraceReference(t.Context(), s.p, ReferenceSettings{Samples: 128, Bounces: 5, Seed: 3})
	if err != nil {
		t.Fatal(err)
	}
	px := s.probesOver(mgl32.Vec3{-2.65, .05, -2.45}, mgl32.Vec3{2.65, 3.95, 2.5}, [3]int{11, 7, 9}, 128)
	// A row across the block's top, just in front of the contact.
	for _, z := range []float32{.5, .65} {
		clip := s.p.Views[0].Proj.Mul4(s.p.Views[0].View).Mul4x1(mgl32.Vec4{0, .36, z, 1})
		y := int((.5 - .5*clip[1]/clip[3]) * float32(s.h))
		var got, want float32
		for x := s.w/2 - 6; x < s.w/2+6; x++ {
			i := y*s.w + x
			got += px[i].Sub(direct[i])[1] / 12
			want += ref.Pixels[i].Indirect[1] * math.Pi / 12
		}
		t.Logf("z %v: probes %v, reference %v", z, got, want)
		if got < .4*want || got > 2.2*want {
			t.Errorf("z %v: probes %v, reference %v", z, got, want)
		}
	}
}

// A probe buried in a thick wall sees the lit room behind it. None of that
// light may reach the dark side.
func TestBuriedProbeLeak(t *testing.T) {
	s := newIndirectStage(t, 96, 72, Config{NoBackgroundPrewarm: true, AntiAliasing: AAOff, RetainGISources: true})
	indirectRoom(s)
	p := s.p
	p.Environment.RayTracing = false
	lit := meanColor(s.probesOver(mgl32.Vec3{-1.98, -1.98, -6.88}, mgl32.Vec3{1.98, 1.98, .88}, [3]int{5, 5, 9}, 128))
	for _, z := range []float32{-3, -2.7, -2.4} {
		// The lamp is behind the wall. The camera is in front of it.
		p.Instances = append(p.Instances[:7], gfx.Instance{Mesh: p.Instances[0].Mesh, Color: mgl32.Vec4{.75, .75, .75, 1},
			Transform: mgl32.Translate3D(0, 0, z).Mul4(mgl32.Scale3D(2.2, 2.2, .4))})
		dark := meanColor(s.converge())
		t.Logf("wall at %v: %v, open %v", z, dark, lit)
		if dark[1] > .003*lit[1] {
			t.Errorf("wall at %v: %v leaks through, open %v", z, dark, lit)
		}
	}
}

// Too few or uneven rays leave patches of light on a plain wall. Compare
// the wall to one lit with eight times the rays, over the distance of a
// patch, so an even difference in brightness does not count.
func TestProbeWallPatches(t *testing.T) {
	run := func(rays int) []mgl32.Vec3 {
		s := newIndirectStage(t, 160, 120, Config{NoBackgroundPrewarm: true, AntiAliasing: AAOff, RetainGISources: true})
		ballRoom(s)
		p := s.p
		p.Instances[2].Color, p.Instances[3].Color = mgl32.Vec4{.95, .075, .025, 1}, mgl32.Vec4{.045, .24, .92, 1}
		p.Views[0].View = mgl32.LookAtV(mgl32.Vec3{0, 2.6, 2.2}, mgl32.Vec3{0, 2.6, -2.5}, mgl32.Vec3{0, 1, 0})
		p.Lights[0].Range = 5.25
		direct := s.settle(2)
		px := s.probesOver(mgl32.Vec3{-2.65, .05, -2.45}, mgl32.Vec3{2.65, 3.95, 2.5}, [3]int{11, 7, 9}, rays)
		for i := range px {
			px[i] = px[i].Sub(direct[i])
		}
		return px
	}
	got, want := run(128), run(1024)
	const w, h, step = 160, 120, 12
	var sum, mean float64
	off := func(i int) float64 {
		d := got[i].Sub(want[i])
		return float64(d[0] + d[1] + d[2])
	}
	n := 0
	for y := range h - step {
		for x := range w - step {
			i := y*w + x
			dx, dy := off(i+step)-off(i), off(i+step*w)-off(i)
			sum += dx*dx + dy*dy
			mean += float64(want[i][0] + want[i][1] + want[i][2])
			n++
		}
	}
	patches := math.Sqrt(sum/float64(2*n)) / (mean / float64(n))
	t.Logf("patches %.2f%%", 100*patches)
	if patches > .014 {
		t.Errorf("patches of %.2f%%", 100*patches)
	}
}
