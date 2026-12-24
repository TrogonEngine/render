package render

import (
	"math"
	"testing"

	"github.com/go-gl/mathgl/mgl32"
	"github.com/trogonengine/core/contracts/gfx"
)

// meets says whether a ray from at along the unit vector d hits c.
func meets(c *gfx.Capsule, at, d mgl32.Vec3) bool {
	ab := c.B.Sub(c.A)
	len2 := ab.Dot(ab)
	s := float32(0)
	near := func() mgl32.Vec3 { return c.A.Add(ab.Mul(s)).Sub(at) }
	for range 32 {
		q := at.Add(d.Mul(max(0, near().Dot(d))))
		if len2 > 0 {
			s = min(1, max(0, q.Sub(c.A).Dot(ab)/len2))
		}
	}
	w := near()
	return w.Sub(d.Mul(max(0, w.Dot(d)))).Len() < c.Radius
}

// skyHidden is the cosine-weighted share of a floor point's sky that c covers.
func skyHidden(c *gfx.Capsule, at mgl32.Vec3) float32 {
	const n = 128
	hits := 0
	for i := range n * n {
		u, a := (float64(i/n)+.5)/n, 2*math.Pi*(float64(i%n)+.5)/n
		sin, cos := math.Sincos(a)
		if meets(c, at, mgl32.Vec3{float32(math.Sqrt(u) * cos), float32(math.Sqrt(1 - u)), float32(math.Sqrt(u) * sin)}) {
			hits++
		}
	}
	return float32(hits) / (n * n)
}

// coneHidden is the share of the cone around c's light that c covers.
func coneHidden(c *gfx.Capsule, at mgl32.Vec3) float32 {
	const n = 128
	l := c.Light.Mul(-1).Normalize()
	x := l.Cross(mgl32.Vec3{0.2, 0.3, 0.9}).Normalize()
	y := l.Cross(x)
	tan := math.Tan(float64(c.Angle))
	hits := 0
	for i := range n * n {
		r, a := tan*math.Sqrt((float64(i/n)+.5)/n), 2*math.Pi*(float64(i%n)+.5)/n
		sin, cos := math.Sincos(a)
		if meets(c, at, l.Add(x.Mul(float32(r*cos))).Add(y.Mul(float32(r*sin))).Normalize()) {
			hits++
		}
	}
	return float32(hits) / (n * n)
}

// A floor in even ambient light is as dark around a capsule as a floor
// under a sky with the capsule's true outline cut out.
func TestCapsuleShadow(t *testing.T) {
	sideBySide(t)
	s := newLightStage(t, false)
	s.add(0, 0, 0, 8, 8)
	s.p.Views[0].Width, s.p.Views[0].Height = 128, 128
	// The sun shines from below: the floor gets its ambient light alone.
	s.p.Sun = gfx.DirectionalLight{Direction: mgl32.Vec3{0, 1, 0}, Color: mgl32.Vec3{1, 1, 1}, Ambient: .5}
	plain := s.draw(t)
	if s.r.views[0].aoOn || plain(64, 64)[0] < 60 {
		t.Fatal("ambient occlusion is on, or the light is off")
	}
	leaning := gfx.Capsule{A: mgl32.Vec3{0, .5, 0}, B: mgl32.Vec3{.8, 1.5, .3}, Radius: .4}
	lying := gfx.Capsule{A: mgl32.Vec3{-1, .5, 0}, B: mgl32.Vec3{1, .5, 0}, Radius: .45}
	ball := gfx.Capsule{A: mgl32.Vec3{0, .8, 0}, B: mgl32.Vec3{0, .8, 0}, Radius: .7}
	slanted := lying
	slanted.Light, slanted.Angle = mgl32.Vec3{.5, -.8, .3}.Normalize(), .5
	upright := gfx.Capsule{A: mgl32.Vec3{0, .3, 0}, B: mgl32.Vec3{0, 1.7, 0}, Radius: .3, Light: mgl32.Vec3{.7, -.7, 0}.Normalize(), Angle: .4}
	points := [][2]int{{64, 64}, {74, 68}, {64, 82}, {86, 64}, {48, 54}, {82, 82}, {96, 64}}
	caps := []gfx.Capsule{leaning, lying, ball, slanted, upright}
	got := make([]func(x, y int) [3]byte, len(caps))
	for i, c := range caps {
		s.p.Capsules = []gfx.Capsule{c}
		got[i] = s.draw(t)
	}
	s.p.Capsules = nil
	if at := s.draw(t); at(64, 64) != plain(64, 64) || s.r.views[0].aoOn {
		t.Error("the shadow stays without a capsule")
	}
	// What a floor that is lit by a part of the light looks like.
	var shades [9]float32
	for i := range shades {
		s.p.Sun.Ambient = max(.5*float32(i)/8, 1e-4)
		shades[i] = float32(s.draw(t)(64, 64)[0])
	}
	for i, c := range caps {
		for _, p := range points {
			k := 6 * float32(math.Tan(.6)) / 64
			world := mgl32.Vec3{(float32(p[0]) + .5 - 64) * k, 0, (float32(p[1]) + .5 - 64) * k}
			hidden := skyHidden(&c, world)
			if c.Light.Len() > 0 {
				hidden = coneHidden(&c, world)
			}
			v := float32(got[i](p[0], p[1])[0])
			n := 1
			for n < 8 && shades[n] < v {
				n++
			}
			seen := 1 - (float32(n-1)+(v-shades[n-1])/(shades[n]-shades[n-1]))/8
			t.Logf("%d at %.2f, %.2f: %.2f hidden, reference %.2f", i, world[0], world[2], seen, hidden)
			if d := seen - hidden; d < -.1 || d > .1 {
				t.Errorf("capsule %d hides %.2f of the light at %.2f, %.2f, its outline %.2f", i, seen, world[0], world[2], hidden)
			}
		}
	}
}

// Broken capsules draw nothing, and those past the limit are counted.
func TestCapsuleLimits(t *testing.T) {
	s := newLightStage(t, false)
	s.add(0, 0, 0, 8, 8)
	s.p.Sun = gfx.DirectionalLight{Direction: mgl32.Vec3{0, 1, 0}, Color: mgl32.Vec3{1, 1, 1}, Ambient: .5}
	nan, inf := float32(math.NaN()), float32(math.Inf(1))
	good := gfx.Capsule{A: mgl32.Vec3{0, .5, 0}, B: mgl32.Vec3{0, 1, 0}, Radius: .4}
	bad := []gfx.Capsule{{}, good, good, good, good, good, good}
	bad[1].Radius = -1
	bad[2].A[1] = nan
	bad[3].Radius = inf
	bad[4].Light[0] = inf
	bad[5].Strength = -1
	bad[6].B[0] = 3e38
	s.p.Capsules = bad
	plain := s.draw(t)
	if len(s.r.capsules.bound) != 0 || s.r.views[0].aoOn || s.r.capsules.buf != 0 {
		t.Errorf("%d broken capsules draw", len(s.r.capsules.bound))
	}
	// Out of the view, nothing turns on either.
	away := good
	away.A[0], away.B[0] = 60, 60
	s.p.Capsules = []gfx.Capsule{away}
	if s.draw(t); s.r.views[0].aoOn || s.r.stats.Capsules.Drawn != 0 {
		t.Error("a capsule out of the view draws")
	}
	s.p.Capsules = []gfx.Capsule{away, good, away, good}
	if at := s.draw(t); at(32, 32)[0] > plain(32, 32)[0]/2 || at(4, 4) != plain(4, 4) || s.r.stats.Capsules.Drawn != 2 {
		t.Errorf("under it %v, far from it %v, open floor %v, %d drawn", at(32, 32), at(4, 4), plain(4, 4), s.r.stats.Capsules.Drawn)
	}
	// A weak one, and one with light from the side.
	good.Strength = .2
	s.p.Capsules = []gfx.Capsule{good}
	if c := s.draw(t)(32, 32); c[0] >= plain(32, 32)[0] || c[0] < plain(32, 32)[0]*3/4 {
		t.Errorf("a fifth of a shadow is %v on %v", c, plain(32, 32))
	}
	s.p.Capsules = make([]gfx.Capsule, gfx.MaxCapsules+5)
	for i := range s.p.Capsules {
		s.p.Capsules[i] = away
	}
	if err := s.r.prepareCapsules(s.p); err != nil {
		t.Fatal(err)
	}
	if n := s.r.stats.Capsules.Overflow; n != 5 || len(s.r.capsules.bound) != gfx.MaxCapsules {
		t.Errorf("%d overflow, %d kept", n, len(s.r.capsules.bound))
	}
	if n := testing.AllocsPerRun(20, func() {
		if err := s.r.prepareCapsules(s.p); err != nil {
			t.Fatal(err)
		}
	}); n != 0 {
		t.Errorf("%v allocations a frame", n)
	}
}

// Traced ambient occlusion has the contact in it: only light from one side
// is left to the capsules.
func TestCapsuleTraced(t *testing.T) {
	c := gfx.Capsule{B: mgl32.Vec3{0, 1, 0}, Radius: .2}
	out := make([]byte, capsuleStride)
	if _, ok := packCapsule(out, &c, 0); ok {
		t.Error("contact doubles traced ambient occlusion")
	}
	c.Light = mgl32.Vec3{0, -.5, 0}
	if b, ok := packCapsule(out, &c, 0); !ok || b[3] < 1 {
		t.Errorf("a capsule with a light of its own is left out, or reaches %v", b)
	}
}
