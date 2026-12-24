package render

import (
	"image"
	"testing"

	"github.com/go-gl/mathgl/mgl32"

	"github.com/trogonengine/core/contracts/gfx"
	"github.com/trogonengine/render/testscene"
)

// lamps puts one unlit square for each into the picture, in pixels.
type lamp struct {
	x, y, half, depth float32
	color             mgl32.Vec3
}

func (s *stage) lamps(list ...lamp) {
	if len(s.p.Instances) == 0 {
		s.p.Instances = append(s.p.Instances, gfx.Instance{Mesh: s.mesh(testscene.CubeMesh()), Material: s.unlit(mgl32.Vec4{1, 1, 1, 1})})
	}
	unit := s.p.Instances[0]
	s.p.Instances = s.p.Instances[:0]
	for _, l := range list {
		px := 2 * l.depth / s.p.Views[0].Proj[5] / float32(s.h) // of a pixel there
		in := unit
		in.Color = l.color.Vec4(1)
		in.Transform = mgl32.Translate3D((l.x-float32(s.w)/2)*px, (float32(s.h)/2-l.y)*px, -l.depth).Mul4(mgl32.Scale3D(l.half*px, l.half*px, .001))
		s.p.Instances = append(s.p.Instances, in)
	}
	if len(list) == 0 {
		unit.Transform = mgl32.Translate3D(0, 0, 50)
		s.p.Instances = append(s.p.Instances, unit)
	}
}

func (s *stage) post(p PostProcess) {
	s.t.Helper()
	if err := s.r.SetPostProcess(p); err != nil {
		s.t.Fatal(err)
	}
}

func brightness(c mgl32.Vec3) float32 { return (c[0] + c[1] + c[2]) / 3 }

// A lamp left of the middle throws ghosts to the right, which go when it is
// covered or behind fog, and when the flare is off nothing more is drawn.
func TestLensFlareImage(t *testing.T) {
	sideBySide(t)
	const w, h = 192, 108
	bulb := lamp{48, 40, 4, 4, mgl32.Vec3{60, 60, 60}}
	across := image.Rect(w/2+4, h/2, w-20, h-8)
	for name, cfg := range lookModes() {
		t.Run(name, func(t *testing.T) {
			s := newStage(t, w, h, cfg)
			s.lamps(bulb)
			plain := s.draw()
			if brightness(meanOf(plain, across)) != 0 || s.r.views[0].look.light.small.id != 0 {
				t.Fatal("something without a flare")
			}
			s.post(PostProcess{Flare: gfx.Flare{Strength: 2}})
			lit := brightness(meanOf(s.draw(), across))
			if lit < .01 {
				t.Errorf("ghosts of %g", lit)
			}
			s.lamps(bulb, lamp{48, 40, 9, 3, mgl32.Vec3{}})
			if got := brightness(meanOf(s.draw(), across)); got > .001 {
				t.Errorf("a covered lamp still flares, %g", got)
			}
			s.lamps(bulb)
			// Black fog takes light and adds none. It lets 1/12 through here.
			s.p.Environment.Fog = gfx.VolumetricFog{Density: .63, BaseHeight: 1000}
			if got := brightness(meanOf(s.draw(), across)); got > .4*lit {
				t.Errorf("a lamp in fog throws %g, a clear one %g", got, lit)
			}
		})
	}
}

// Sources that move, and one more than are drawn, may not make it jump.
func TestLensFlareSteady(t *testing.T) {
	sideBySide(t)
	const w, h = 768, 432
	s := newStage(t, w, h, Config{AntiAliasing: AAOff})
	s.post(PostProcess{Flare: gfx.Flare{Strength: 1, Burst: -1}})
	total := func() float32 { return brightness(meanOf(s.draw(), image.Rect(w/2, h/2, w, h))) }
	last, most := float32(-1), float32(0)
	slide, grow := [2]int{0, 30}, [2]int{0, 16}
	if !onVulkan() { // the steps that matter, as each picture takes seconds
		slide, grow = [2]int{6, 11}, [2]int{8, 13}
	}
	for i := slide[0]; i < slide[1]; i++ { // over a border of the 24 pixel tiles, at 168
		s.lamps(lamp{160 + float32(i), 160, 6, 4, mgl32.Vec3{60, 60, 60}})
		now := total()
		if last >= 0 && mgl32.Abs(now-last) > .08*last {
			t.Errorf("step %d went from %g to %g", i, last, now)
		}
		last, most = now, max(most, now)
	}
	if most < .003 {
		t.Fatal("no flare", most)
	}
	// Twelve lamps, and a thirteenth that grows until it takes a place.
	var many []lamp
	for i := range 12 {
		many = append(many, lamp{40 + 56*float32(i), 32, 6, 4, mgl32.Vec3{40, 40, 40}})
	}
	last = -1
	for i := grow[0]; i < grow[1]; i++ {
		c := 4 * float32(i)
		s.lamps(append(many, lamp{120, 160, 6, 4, mgl32.Vec3{c, c, c}})...)
		now := total()
		if last >= 0 && mgl32.Abs(now-last) > .3*max(last, .01) {
			t.Errorf("lamp of %g: from %g to %g", c, last, now)
		}
		last = now
	}
}

// The aperture's blades shape the ghosts.
func TestLensFlareIris(t *testing.T) {
	const w, h = 192, 108
	s := newStage(t, w, h, Config{AntiAliasing: AAOff})
	s.lamps(lamp{48, 40, 4, 4, mgl32.Vec3{60, 60, 60}})
	s.post(PostProcess{Flare: gfx.Flare{Strength: 2, Halo: -1, Burst: -1}})
	area := func(i gfx.Iris) (n int) {
		s.p.Views[0].Optics.Iris = i
		img := s.draw()
		for y := h / 2; y < h; y++ {
			for x := w / 2; x < w; x++ {
				if brightness(rgbOf(img.NRGBAAt(x, y))) > .01 {
					n++
				}
			}
		}
		return n
	}
	round, three, thin := area(gfx.Iris{Roundness: 1, Blades: 8}), area(gfx.Iris{Blades: 3}), area(gfx.Iris{Blades: 8, Roundness: 1, Squeeze: .5})
	if three > round*3/4 || thin > round*3/4 || three < round/6 || thin < round/6 {
		t.Errorf("ghosts cover %d pixels round, %d with three blades, %d squeezed", round, three, thin)
	}
}

// The sun counts for more than what the sky draws of it, while it shows.
func TestLensFlareSun(t *testing.T) {
	sideBySide(t)
	const w, h = 192, 108
	s := newStage(t, w, h, Config{AntiAliasing: AAOff})
	s.p.Environment.Air = gfx.Air{Density: 1}
	s.p.Sun = gfx.DirectionalLight{Direction: mgl32.Vec3{.35, -.18, 1}, Color: mgl32.Vec3{2.5, 2.5, 2.5}}
	s.lamps()
	diff := func() float32 {
		s.post(PostProcess{})
		a := brightness(meanOf(s.draw(), image.Rect(0, 0, w, h)))
		s.post(PostProcess{Flare: gfx.Flare{Strength: 1}})
		return brightness(meanOf(s.draw(), image.Rect(0, 0, w, h))) - a
	}
	open := diff()
	at := s.r.sunInView(&s.p.Views[0])
	s.lamps(lamp{at[0] * w, at[1] * h, 8, 3, mgl32.Vec3{}})
	if covered := diff(); open < .002 || mgl32.Abs(covered) > .1*open {
		t.Errorf("the sun adds %g, behind a wall %g; it is at %v", open, covered, at)
	}
}

// Film glows red beside a light, never on it, and more so than green and blue.
func TestHalationImage(t *testing.T) {
	sideBySide(t)
	const w, h = 192, 108
	for name, cfg := range lookModes() {
		t.Run(name, func(t *testing.T) {
			s := newStage(t, w, h, cfg)
			s.lamps(lamp{w / 2, h / 2, 14, 4, mgl32.Vec3{8, 8, 8}}, lamp{20, 20, 10, 4, mgl32.Vec3{.5, .5, .5}})
			plain := s.draw()
			s.post(PostProcess{Halation: gfx.Halation{Strength: 1, Radius: .03}})
			img := s.draw()
			beside := meanOf(img, image.Rect(w/2+17, h/2-4, w/2+19, h/2+4))
			if beside[0] < .1 || beside[0] < 1.5*beside[1] || beside[1] < beside[2] {
				t.Errorf("beside the light %v", beside)
			}
			if far := meanOf(img, image.Rect(w-20, 4, w-4, h-4)); far.Len() > .004 {
				t.Errorf("far from it %v", far)
			}
			if a, b := meanOf(img, image.Rect(14, 14, 26, 26)), meanOf(plain, image.Rect(14, 14, 26, 26)); a.Sub(b).Len() > .004 {
				t.Errorf("a grey patch went from %v to %v", b, a)
			}
		})
	}
}

// A dark half and a bright one move toward grey, evenly up to the edge between
// them, and a pattern in the dark keeps its contrast.
func TestLocalExposureImage(t *testing.T) {
	sideBySide(t)
	const w, h = 192, 108
	dark, bright := mgl32.Vec3{.012, .012, .012}, mgl32.Vec3{5, 4.5, 4}
	halves := func(d, b mgl32.Vec3) []lamp {
		list := []lamp{{0, h / 2, w / 2, 4, d}, {w, h / 2, w / 2, 4.01, b}}
		for y := range 4 {
			list = append(list, lamp{24, 30 + 12*float32(y), 3, 3.9, d.Mul(1.5)})
		}
		return list
	}
	for name, cfg := range lookModes() {
		t.Run(name, func(t *testing.T) {
			s := newStage(t, w, h, cfg)
			s.lamps(halves(dark, bright)...)
			plain := s.draw()
			s.post(PostProcess{LocalExposure: gfx.LocalExposure{Shadows: .6, Highlights: .6}})
			img := s.draw()
			at := func(img *image.NRGBA, x, y int) mgl32.Vec3 { return meanOf(img, image.Rect(x-2, y-2, x+3, y+3)) }
			if a, b := at(plain, 60, 20), at(img, 60, 20); b[0] < a[0]+.1 {
				t.Errorf("the dark went from %v to %v", a, b)
			}
			if a, b := at(plain, 150, 54), at(img, 150, 54); b[0] > a[0]-.03 || b[0]-b[2] < a[0]-a[2]+.005 {
				t.Errorf("the light went from %v to %v", a, b)
			}
			for _, x := range []int{w/2 - 5, w/2 + 5} {
				far := 60
				if x > w/2 {
					far = 170
				}
				if a, b := at(img, x, 54), at(img, far, 54); a.Sub(b).Len() > .035 {
					t.Errorf("a halo at %d: %v, far from the edge %v", x, a, b)
				}
			}
			if a, b := at(plain, 24, 42)[0]-at(plain, 40, 20)[0], at(img, 24, 42)[0]-at(img, 40, 20)[0]; b < a {
				t.Errorf("the pattern's contrast went from %g to %g", a, b)
			}
		})
	}
	// Middle grey is where it all goes, so it stays.
	s := newStage(t, w, h, Config{AntiAliasing: AAOff})
	s.lamps(lamp{w / 2, h / 2, w, 4, mgl32.Vec3{.18, .18, .18}})
	a := rgbOf(s.draw().NRGBAAt(90, 50))
	s.post(PostProcess{LocalExposure: gfx.LocalExposure{Shadows: 1, Highlights: 1, Detail: 1}})
	if b := rgbOf(s.draw().NRGBAAt(90, 50)); a.Sub(b).Len() > .01 {
		t.Errorf("grey went from %v to %v", a, b)
	}
}
