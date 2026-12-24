package render

import (
	"bytes"
	"math"
	"testing"

	"github.com/go-gl/mathgl/mgl32"

	"github.com/trogonengine/core/contracts/gfx"
)

func TestAutoExposure(t *testing.T) {
	const w, h = 33, 17
	s := newStage(t, w, h, Config{AntiAliasing: AAOff, TargetBucket: 64})
	light := func(v float64) { s.p.Views[0].Clear = gfx.Color{R: v, G: v, B: v, A: 1} }
	grey := func(v float32) mgl32.Vec3 { return mgl32.Vec3{v, v, v} }
	s.p.Views[0].Lens = gfx.Lens{AutoExposure: true, SpeedUp: 2, SpeedDown: .5}
	light(.04)
	s.p.Elapsed = 0
	// draw leaves the lens out until its pipelines are built, and the first
	// measurement counts at once.
	wantPixel(t, "first frame", s.draw(), 5, 5, grey(.18))
	frame := func() {
		t.Helper()
		if err := s.r.Render(s.p); err != nil {
			t.Fatal(err)
		}
	}
	// Four times the light: the exposure falls by two stops, at SpeedUp.
	light(.16)
	frame()
	wantPixel(t, "no time passed", s.read(), 5, 5, grey(.16*.18/.04))
	s.p.Elapsed = .25
	frame()
	ev := math.Log2(.18/.04) - 2*(1-math.Exp(-.5))
	wantPixel(t, "a quarter second", s.read(), 5, 5, grey(.16*float32(math.Exp2(ev))))
	s.p.Elapsed = 100
	frame()
	wantPixel(t, "settled", s.read(), 5, 5, grey(.18))
	// Back to the dark, at SpeedDown.
	light(.04)
	s.p.Elapsed = 1
	frame()
	ev = math.Log2(.18/.16) + 2*(1-math.Exp(-.5))
	wantPixel(t, "a darker scene", s.read(), 5, 5, grey(.04*float32(math.Exp2(ev))))
	// The limits hold, and the scene's own exposure comes on top.
	s.p.Views[0].Lens.MinEV, s.p.Views[0].Lens.MaxEV = -1, 1
	s.p.Elapsed = 100
	frame()
	wantPixel(t, "the most", s.read(), 5, 5, grey(.08))
	s.p.Environment.Exposure = 2
	frame()
	wantPixel(t, "with exposure", s.read(), 5, 5, grey(.16))
	// Another size keeps the exposure; switching it off forgets it.
	s.p.Views[0].Width, s.p.Elapsed = 200, 0
	light(.08)
	frame()
	s.w = 200
	wantPixel(t, "resized", s.read(), 150, 5, grey(.32))
}

func TestVignetteAndGrain(t *testing.T) {
	const w, h = 64, 36
	s := newStage(t, w, h, Config{AntiAliasing: AAOff})
	s.p.Views[0].Clear = gfx.Color{R: .3, G: .3, B: .3, A: 1}
	plain := s.draw()
	s.p.Views[0].Lens = gfx.Lens{Vignette: .8}
	img := s.draw()
	for _, at := range [][2]int{{32, 18}, {0, 0}, {63, 35}, {63, 18}, {32, 0}} {
		dx, dy := (float64(at[0])+.5)-w/2, (float64(at[1])+.5)-h/2
		r2 := (dx*dx + dy*dy) / (w*w/4 + h*h/4)
		v := float32(.3 * (1 - .8*r2*r2))
		wantPixel(t, "vignette", img, at[0], at[1], mgl32.Vec3{v, v, v})
	}
	s.p.Views[0].Lens = gfx.Lens{Grain: .5}
	s.p.Frame = 7
	a := s.draw()
	if b := s.draw(); !bytes.Equal(a.Pix, b.Pix) {
		t.Error("the same frame has other grain")
	}
	sum, differ := 0, 0
	for i := 0; i < len(a.Pix); i += 4 {
		sum += int(a.Pix[i]) - int(plain.Pix[i])
		if a.Pix[i] != plain.Pix[i] {
			differ++
		}
	}
	if n := w * h; differ < n*8/10 || sum/n > 3 || sum/n < -3 {
		t.Errorf("grain changed %d of %d pixels by %d on average", differ, n, sum/n)
	}
	s.p.Frame = 8
	if bytes.Equal(a.Pix, s.draw().Pix) {
		t.Error("the grain stands still")
	}
	nan := float32(math.NaN())
	s.p.Views[0].Lens = gfx.Lens{Grain: nan, Vignette: nan, FStop: nan, FocusDistance: 1}
	if !bytes.Equal(plain.Pix, s.draw().Pix) {
		t.Error("a lens that makes no sense changed the image")
	}
}

// The edge of a bright wall against a black background keeps its place and
// spreads by the thin lens's disk, unless the wall is in focus.
func TestDepthOfField(t *testing.T) {
	sideBySide(t)
	const w, h = 200, 200
	s := newStage(t, w, h, Config{AntiAliasing: AAOff})
	s.p.Instances = []gfx.Instance{{Mesh: s.mesh(solid()), Material: s.unlit(mgl32.Vec4{1, 1, 1, 1}), Color: mgl32.Vec4{.5, .5, .5, 1},
		Transform: mgl32.Translate3D(-20, -10, -11).Mul4(mgl32.Scale3D(20, 20, 1))}}
	// A wall behind it, as far as the background.
	width := func() int {
		img := s.draw()
		n := 0
		for x := range w {
			if c := img.NRGBAAt(x, h/2).R; c > shown(.5*.03) && c < shown(.5*.97) {
				n++
			}
		}
		if l, r := img.NRGBAAt(10, h/2).R, img.NRGBAAt(w-10, h/2).R; l < shown(.5)-1 || r != 0 {
			t.Errorf("away from the edge: %d and %d", l, r)
		}
		return n
	}
	if n := width(); n > 1 {
		t.Fatalf("the edge is %d pixels wide without a lens", n)
	}
	lens := &s.p.Views[0].Lens
	*lens = gfx.Lens{FStop: 1.4, FocusDistance: 10}
	// In focus the wall stays sharp; the endless black behind spreads, but
	// not over the wall.
	img := s.draw()
	if c := img.NRGBAAt(w/2-3, h/2).R; c < shown(.5)-1 {
		t.Errorf("the background spread over the focused wall: %d", c)
	}
	// Focused at 1 m, the wall at 10 m spreads to a disk whose radius in
	// pixels is h/sensor/2 * f^2/(N (s-f)) * (d-s)/d.
	focal := .012 * float64(s.p.Views[0].Proj[5])
	radius := func(stop float64) float64 { return h / .024 / 2 * focal * focal / (stop * (1 - focal)) * .9 }
	last := 0
	for _, stop := range []float64{4, 2, 1.4} {
		*lens = gfx.Lens{FStop: float32(stop), FocusDistance: 1}
		want := 2 * min(radius(stop), maxBlur*h)
		got := width()
		t.Logf("f/%g: radius %.2f, edge %d pixels", stop, radius(stop), got)
		if float64(got) > want+3 || got < last {
			t.Errorf("f/%g: the edge is %d pixels wide, the disk %.1f", stop, got, want)
		}
		last = got
	}
	if last < 3 {
		t.Errorf("the widest edge is only %d pixels", last)
	}
	if err := s.r.SetPreset("Low"); err != nil {
		t.Fatal(err)
	}
	s.draw()
	for _, p := range s.r.cmds.Passes {
		if p.Label == "dof" {
			t.Error("the Low preset blurs")
		}
	}
}

func BenchmarkAtmosphere(b *testing.B) {
	for _, on := range []string{"plain", "fog", "decals", "exposure", "focus"} {
		b.Run(on, func(b *testing.B) {
			s := newStage(b, 640, 360, Config{AntiAliasing: AAOff})
			s.p.Instances = []gfx.Instance{{Mesh: s.mesh(solid()), Color: mgl32.Vec4{1, 1, 1, 1}, Transform: mgl32.Translate3D(-2, -2, -6).Mul4(mgl32.Scale3D(4, 4, 1))}}
			switch on {
			case "fog":
				s.p.Fog = gfx.Fog{Density: .1, Falloff: .1}
			case "decals":
				for i := range 16 {
					s.p.Decals = append(s.p.Decals, gfx.Decal{Transform: mgl32.Translate3D(float32(i%4)-1.5, float32(i/4)-1.5, -5), Color: mgl32.Vec4{1, 0, 0, 1}})
				}
			case "exposure":
				s.p.Views[0].Lens.AutoExposure = true
			case "focus":
				s.p.Views[0].Lens = gfx.Lens{FStop: 1, FocusDistance: 1}
			}
			s.draw()
			for b.Loop() {
				if err := s.r.Render(s.p); err != nil {
					b.Fatal(err)
				}
				if err := s.r.dev.Wait(s.r.last); err != nil {
					b.Fatal(err)
				}
			}
		})
	}
}
