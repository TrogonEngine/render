package render

import (
	"testing"

	"github.com/go-gl/mathgl/mgl32"
	"github.com/trogonengine/core/contracts/gfx"
)

// The moon lights what the sun does not, casts its own shadows beside the
// sun's, and leaves both as they were when it sets.
func TestMoon(t *testing.T) {
	sideBySide(t)
	for _, paged := range []bool{false, true} {
		s := newLightStage(t, paged)
		s.add(0, 0, 0, 8, 8)
		s.add(0, 1.5, 0, 1, 1)
		sun := gfx.DirectionalLight{Direction: mgl32.Vec3{-1.3, -1, 0}, Color: mgl32.Vec3{1, 0, 0}, Shadows: true, Angle: -1}
		moon := gfx.DirectionalLight{Direction: mgl32.Vec3{1.3, -1, 0}, Color: mgl32.Vec3{0, 0, 1}, Shadows: true, Angle: -1}
		s.p.Sun = sun
		alone := s.draw(t)
		if alone(16, 32)[0] > 20 || alone(48, 32)[0] < 60 || s.r.lightExtras.on || s.r.moon.layers != 0 {
			t.Fatalf("paged %v: the sun alone %v %v, moon layers %d", paged, alone(16, 32), alone(48, 32), s.r.moon.layers)
		}
		s.p.Moon = moon
		at := s.draw(t)
		wantHue(t, "in the sun's shadow", at(16, 32), false, false, true)
		wantHue(t, "in the moon's shadow", at(48, 32), true, false, false)
		wantHue(t, "in the open", at(32, 12), true, false, true)
		// By itself, with slices of its own.
		s.p.Sun = gfx.DirectionalLight{}
		at = s.draw(t)
		wantHue(t, "moon alone, its shadow", at(48, 32), false, false, false)
		wantHue(t, "moon alone, elsewhere", at(16, 32), false, false, true)
		// A caster that moves takes its shadow along.
		s.p.Instances[1].Transform[14] = 2.4
		if c := s.draw(t)(48, 32); c[2] < 60 {
			t.Errorf("paged %v: the moon's shadow stayed behind: %v", paged, c)
		}
		s.p.Instances[1].Transform[14] = 0
		s.p.Moon.Channels = 1
		s.p.Instances[1].Channels = 2
		if c := s.draw(t)(48, 32); c[2] < 60 {
			t.Errorf("paged %v: a roof out of the moon's channels casts its shadow: %v", paged, c)
		}
		s.p.Instances[1].Channels = 0
		s.p.Moon.Shadows, s.p.Moon.Channels = false, 0
		if c := s.draw(t)(48, 32); c[2] < 60 {
			t.Errorf("paged %v: a moon without shadows casts one: %v", paged, c)
		}
		s.p.Sun, s.p.Moon = sun, gfx.DirectionalLight{}
		at = s.draw(t)
		for _, px := range [][2]int{{16, 32}, {48, 32}, {32, 12}} {
			if at(px[0], px[1]) != alone(px[0], px[1]) {
				t.Errorf("paged %v: after the moon set %v, before it rose %v", paged, at(px[0], px[1]), alone(px[0], px[1]))
			}
		}
	}
}

// Rays see the moon where they hit: the wall that a mirror shows.
func TestMoonReflection(t *testing.T) {
	s, at := mirrorStage(t)
	p := s.p
	p.Moon = gfx.DirectionalLight{Direction: mgl32.Vec3{0, -1, 1}, Color: mgl32.Vec3{0, 0, 3}}
	wantHue(t, "a moonlit wall in the mirror", at(), false, false, true)
	p.Moon.Direction = mgl32.Vec3{0, -1, -1}
	wantHue(t, "the wall with the moon behind it", at(), false, false, false)
}
