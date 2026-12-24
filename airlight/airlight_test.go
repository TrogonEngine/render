package airlight

import (
	"math"
	"testing"

	"github.com/go-gl/mathgl/mgl32"
	"github.com/trogonengine/core/contracts/gfx"
)

func sun(elevation float64) gfx.DirectionalLight {
	s, c := math.Sincos(elevation * math.Pi / 180)
	return gfx.DirectionalLight{Direction: mgl32.Vec3{float32(-c), float32(-s), 0}, Color: mgl32.Vec3{1, 1, 1}}
}

func luma(c mgl32.Vec3) float32 { return .2126*c[0] + .7152*c[1] + .0722*c[2] }

func TestSunReddensAndSets(t *testing.T) {
	a := New(gfx.Air{Density: 1})
	noon, low := a.Sunlight(mgl32.Vec3{0, 0, 0}, sun(90)), a.Sunlight(mgl32.Vec3{0, 0, 0}, sun(3))
	// The Earth lets about these shares of the overhead sun through.
	for c, want := range [3]float32{.93, .87, .76} {
		if d := noon[c] - want; d < -.03 || d > .03 {
			t.Errorf("overhead sun %v, want channel %d near %v", noon, c, want)
		}
	}
	if low[0] < 2.5*low[2] || low[0] >= noon[0] {
		t.Errorf("sun 3 degrees up %v is not red against %v", low, noon)
	}
	if got := a.Sunlight(mgl32.Vec3{0, 0, 0}, sun(-1)); got != (mgl32.Vec3{}) {
		t.Errorf("the sun still shines from below the horizon: %v", got)
	}
	// A mountain or a cloud keeps the sun longer than the valley.
	if got := a.Sunlight(mgl32.Vec3{0, 10000, 0}, sun(-1)); luma(got) < .02 {
		t.Errorf("no sun 10 km up as it sets on the ground: %v", got)
	}
	// Its disc goes bit by bit.
	last := float32(1)
	for e := .5; e >= -.5; e -= .05 {
		l := luma(a.Sunlight(mgl32.Vec3{0, 0, 0}, sun(e)))
		if l > last || last < 1 && last-l > .03 {
			t.Fatalf("the setting sun jumps from %v to %v at %v degrees", last, l, e)
		}
		last = l
	}
}

func TestSkyColours(t *testing.T) {
	a := New(gfx.Air{Density: 1})
	up := mgl32.Vec3{0, 1, 0}
	day := a.Look(mgl32.Vec3{0, 0, 0}, up, sun(60))
	if !(day[2] > 2*day[0] && day[2] > day[1] && day[1] > day[0]) {
		t.Errorf("zenith at noon %v is not blue", day)
	}
	// A clear sky is about a tenth as bright as paper in the sun.
	if l := luma(day); l < .03 || l > .2 {
		t.Errorf("zenith at noon has luminance %v", l)
	}
	west := a.Look(mgl32.Vec3{0, 0, 0}, mgl32.Vec3{1, .03, 0}, sun(1))
	if west[0] < 1.5*west[2] {
		t.Errorf("sky at sunset %v is not red", west)
	}
	// Ozone keeps the zenith blue at twilight.
	dusk := a.Look(mgl32.Vec3{0, 0, 0}, up, sun(-4))
	if !(dusk[2] > 1.5*dusk[0]) || luma(dusk) > .05*luma(day) || luma(dusk) <= 0 {
		t.Errorf("zenith at dusk %v against %v by day", dusk, day)
	}
	hazy := New(gfx.Air{Density: 1, Haze: 8})
	ratio := func(c mgl32.Vec3) float32 { return c[2] / c[0] }
	side := mgl32.Vec3{0, .1, 1}
	if ratio(hazy.Look(mgl32.Vec3{0, 0, 0}, side, sun(50))) >= ratio(a.Look(mgl32.Vec3{0, 0, 0}, side, sun(50))) {
		t.Error("haze does not whiten the horizon")
	}
}

func TestSpace(t *testing.T) {
	a := New(gfx.Air{Density: 1})
	const high = 400_000
	if got := a.Look(mgl32.Vec3{0, high, 0}, mgl32.Vec3{0, 1, 0}, sun(45)); got != (mgl32.Vec3{}) {
		t.Errorf("sky above the air is %v, want black", got)
	}
	if got := a.Look(mgl32.Vec3{0, high, 0}, mgl32.Vec3{0, -1, 0}, sun(45)); luma(got) < .05 {
		t.Errorf("planet from space is %v", got)
	}
	// The limb: just above the planet's edge there is air and no ground.
	r := 6360.
	edge := -math.Sqrt(1 - math.Pow((r+15)/(r+400), 2))
	limb := a.Look(mgl32.Vec3{0, high, 0}, mgl32.Vec3{float32(math.Sqrt(1 - edge*edge)), float32(edge), 0}, sun(45))
	if limb[2] < limb[0] || luma(limb) < .01 {
		t.Errorf("limb from space is %v, want blue", limb)
	}
}

func TestTableMapping(t *testing.T) {
	a := New(gfx.Air{Density: 1})
	for _, h := range []float64{.002, .3, 5, 40, 90} {
		for _, mu := range []float64{1, .5, .1, .01} {
			u, v := a.throughUV(h, mu)
			gh, gmu := a.throughAt(u, v)
			if math.Abs(gh-h) > 1e-6*(1+h) || math.Abs(gmu-mu) > 1e-6 {
				t.Errorf("height %v cosine %v comes back as %v %v", h, mu, gh, gmu)
			}
			want, got := a.cross(h, mu), a.sunlight(h, mu, 0)
			for c := range 3 {
				if math.Abs(want[c]-got[c]) > .012 {
					t.Errorf("table at height %v cosine %v is %v, want %v", h, mu, got, want)
				}
			}
		}
	}
}

func TestRoundPlanet(t *testing.T) {
	flat := New(gfx.Air{Density: 1})
	// The same planet seen from its side, at a hundredth of its size.
	round := New(gfx.Air{Density: 1, Round: true, Scale: 100, Center: mgl32.Vec3{-63600, 7, 0}})
	l := sun(30)
	turned := l
	turned.Direction = mgl32.Vec3{l.Direction[1], -l.Direction[0], 0}
	want := flat.Look(mgl32.Vec3{0, 2000, 0}, mgl32.Vec3{.5, .3, 0}, l)
	got := round.Look(mgl32.Vec3{20, 7, 0}, mgl32.Vec3{.3, -.5, 0}, turned)
	if got.Sub(want).Len() > .01*want.Len() {
		t.Errorf("on the side of a round planet the sky is %v, want %v", got, want)
	}
	if got, want := round.Sunlight(mgl32.Vec3{20, 7, 0}, turned), flat.Sunlight(mgl32.Vec3{0, 2000, 0}, l); got.Sub(want).Len() > .01 {
		t.Errorf("sunlight %v, want %v", got, want)
	}
}

func TestInvalidAir(t *testing.T) {
	nan := float32(math.NaN())
	for _, a := range []gfx.Air{{Density: nan}, {Density: -1}, {Density: 1, Radius: 100}, {Density: 1, Anisotropy: 1}, {Density: 1, SeaLevel: nan}, {Density: 1, Ground: mgl32.Vec3{2, 0, 0}}} {
		if a.Valid() {
			t.Errorf("%+v passes as valid", a)
		}
	}
	if !(gfx.Air{Density: 1}).Valid() {
		t.Error("the Earth is not valid")
	}
}

func BenchmarkTables(b *testing.B) {
	for b.Loop() {
		New(gfx.Air{Density: 1})
	}
}
