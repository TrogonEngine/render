package render

import (
	"bytes"
	"image"
	"os"
	"testing"

	"github.com/go-gl/mathgl/mgl32"

	"github.com/trogonengine/core/contracts/gfx"
)

// stripes stand far behind, over the whole picture but its left quarter.
func stripes(w, h int) []lamp {
	var list []lamp
	for x := w/4 + 4; x < w; x += 8 {
		for y := 2; y < h; y += 4 {
			list = append(list, lamp{float32(x), float32(y), 2.01, 40, mgl32.Vec3{.6, .6, .6}})
		}
	}
	return list
}

func moved8(a, b *image.NRGBA, area image.Rectangle) (n int) {
	for y := area.Min.Y; y < area.Max.Y; y++ {
		for x := area.Min.X; x < area.Max.X; x++ {
			if d := rgbOf(a.NRGBAAt(x, y)).Sub(rgbOf(b.NRGBAAt(x, y))); d.Len() > .1 {
				n++
			}
		}
	}
	return n
}

func change(a, b *image.NRGBA, area image.Rectangle) (sum float32) {
	for y := area.Min.Y; y < area.Max.Y; y++ {
		for x := area.Min.X; x < area.Max.X; x++ {
			sum += rgbOf(a.NRGBAAt(x, y)).Sub(rgbOf(b.NRGBAAt(x, y))).Len()
		}
	}
	return sum
}

// Hot air moves what is behind it, and neither what stands before it nor what
// is beside it.
func TestHeatVolumeImage(t *testing.T) {
	sideBySide(t)
	const w, h = 192, 108
	hot := gfx.HeatVolume{Shape: gfx.FogBox, Transform: mgl32.Translate3D(2, 0, -8).Mul4(mgl32.Scale3D(4, 6, 2)), Strength: 1.5, Size: .3}
	for name, cfg := range lookModes() {
		t.Run(name, func(t *testing.T) {
			s := newStage(t, w, h, cfg)
			post := lamp{140, 54, 12, 4, mgl32.Vec3{.05, .5, .1}}
			s.lamps(append(stripes(w, h), post)...)
			plain := s.draw()
			if s.r.views[0].look.heat.shift.id != 0 {
				t.Fatal("work without hot air")
			}
			s.p.HeatVolumes = []gfx.HeatVolume{hot}
			img := s.draw()
			behind, before := image.Rect(100, 10, 125, 98), image.Rect(131, 45, 149, 63)
			if n := moved8(plain, img, behind); n < 200 {
				t.Errorf("hot air moves %d pixels", n)
			}
			if a, b := meanOf(plain, before), meanOf(img, before); a.Sub(b).Len() > .01 {
				t.Errorf("what stands before it went from %v to %v", a, b)
			}
			if n := moved8(plain, img, image.Rect(50, 4, 80, 104)); n > 0 && !s.r.temporal() {
				t.Errorf("%d pixels beside it moved", n)
			}
			if name != "off" {
				return
			}
			s.p.HeatVolumes[0].Offset[1] = .5
			if n := moved8(img, s.draw(), behind); n < 100 {
				t.Errorf("rising air changes %d pixels", n)
			}
			s.p.HeatVolumes[0].Strength = 0
			if !bytes.Equal(s.draw().Pix, plain.Pix) {
				t.Error("cold air changes the picture")
			}
		})
	}
}

// What touches the air hardly moves, and does not smear over the sky beside it.
// It is a seventh here of what something far away moves.
func TestHeatDepth(t *testing.T) {
	sideBySide(t)
	// Outlines blur by a pixel, which counts for more in a small picture.
	w, h, most := 960, 540, float32(.3)
	if !onVulkan() {
		w, h, most = 480, 270, .45
	}
	k := float32(w) / 960
	s := newStage(t, w, h, Config{AntiAliasing: AAOff})
	hot := []gfx.HeatVolume{{Shape: gfx.FogBox, Transform: mgl32.Translate3D(2, 0, -8).Mul4(mgl32.Scale3D(4, 6, 2)), Strength: 1.5, Size: .3}}
	changed := func(depth float32) float32 {
		s.p.HeatVolumes = nil
		s.lamps(lamp{590 * k, 270 * k, 60 * k, depth, mgl32.Vec3{.6, .6, .6}})
		a := s.draw()
		s.p.HeatVolumes = hot
		return change(a, s.draw(), image.Rect(int(490*k), int(170*k), int(690*k), int(370*k)))
	}
	if far, near := changed(60), changed(9.02); far < 100*k*k || near > most*far {
		t.Errorf("a post close behind it changes by %g, one far away by %g", near, far)
	}
}

// The heat of a particle works without the particle, on both kinds.
func TestHeatParticles(t *testing.T) {
	const w, h = 192, 108
	s := newStage(t, w, h, Config{AntiAliasing: AAOff})
	s.lamps(stripes(w, h)...)
	plain := s.draw()
	area := image.Rect(90, 10, 180, 98)
	look := gfx.ParticleLook{Blend: gfx.ParticleUnseen}
	s.p.Looks = []gfx.ParticleLook{look}
	puff := gfx.Billboard{Position: mgl32.Vec3{2, 0, -8}, HalfSize: mgl32.Vec2{2, 2}, Color: mgl32.Vec4{5, 0, 0, 1}, Look: 1, Seconds: .4, Seed: .3}
	s.p.Billboards = []gfx.Billboard{puff}
	if !bytes.Equal(s.draw().Pix, plain.Pix) {
		t.Error("an unseen particle shows")
	}
	s.p.Looks[0].Heat = 3
	img := s.draw()
	if n := moved8(plain, img, area); n < 200 {
		t.Errorf("a hot particle moves %d pixels", n)
	}
	for y := range h {
		for x := range w {
			if c := img.NRGBAAt(x, y); int(c.R) > int(c.G)+3 {
				t.Fatalf("the particle's colour shows at %d, %d: %v", x, y, c)
			}
		}
	}
	// Behind the stripes it does nothing.
	s.p.Billboards[0].Position = mgl32.Vec3{12, 0, -60}
	if !bytes.Equal(s.draw().Pix, plain.Pix) {
		t.Error("a particle behind everything moves it")
	}
	// One that shows has both.
	s.p.Billboards[0] = puff
	s.p.Looks[0].Blend = gfx.ParticleAlpha
	if c := s.draw().NRGBAAt(121, 54); int(c.R) < int(c.G)+50 {
		t.Errorf("the particle does not show, %v", c)
	}
	if os.Getenv("GOD3_GFX_BACKEND") != "vulkan" {
		return // GPU emitters need compute
	}
	s.p.Billboards, s.p.Looks[0].Blend = nil, gfx.ParticleUnseen
	s.p.GPUEmitters = []gfx.GPUEmitter{{Seed: 3, Count: 40, Lifetime: 60, Origin: mgl32.Vec3{2, 0, -8}, Spread: mgl32.Vec3{1, 1, .2},
		Start: mgl32.Vec2{1, 1}, End: mgl32.Vec2{1, 1}, Color: mgl32.Vec4{5, 0, 0, .8}, Look: 1}}
	s.p.Tick = 30
	img = s.draw()
	if n := moved8(plain, img, area); n < 200 {
		t.Errorf("hot GPU particles move %d pixels", n)
	}
	if c := meanOf(img, area); c[0] > c[1]+.01 {
		t.Errorf("unseen GPU particles show, %v", c)
	}
}
