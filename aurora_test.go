package render

import (
	"math"
	"slices"
	"testing"

	"github.com/go-gl/mathgl/mgl32"

	"github.com/trogonengine/core/contracts/gfx"
	"github.com/trogonengine/render/testscene"
)

// band is the mean light of a wide view to a side at a height.
func (s *stage) band(around, up float64) mgl32.Vec3 {
	eye := mgl32.Vec3{0, 2, 0}
	s.look(eye, eye.Add(aim(around, up)))
	s.p.Views[0].Proj = gfx.PerspectiveReverseZ(.3, 1, .05)
	s.p.Views[0].Lens.Cut = true
	s.draw()
	return meanColor(s.hdr())
}

func TestAuroraInTheSky(t *testing.T) {
	sideBySide(t)
	s := newStage(t, 64, 64, Config{AntiAliasing: AAOff, DisableRayTracing: true})
	dark := mgl32.Vec3{.001, .001, .001}
	s.p.Environment.Sky = gfx.Sky{Zenith: dark, Horizon: dark, Ground: dark}
	s.p.Environment.Daylight, s.p.Environment.NoBloom = gfx.Daylight{}, true
	s.p.Sun = gfx.DirectionalLight{}
	a := &s.p.Environment.Aurora
	*a = gfx.Aurora{Strength: 1, Distance: 500, Time: 50}
	s.band(0, 15)
	s.settle(3)
	// A band of the curtains is some 80 km wide, so look at a few sides.
	around := func(center, up float64) (sum mgl32.Vec3) {
		for d := -40.; d <= 40; d += 20 {
			sum = sum.Add(s.band(center+d, up).Mul(.2))
		}
		return sum
	}
	pole, away, below := around(0, 13), around(180, 13), s.band(0, -30)
	if pole[1] < .01 || pole[1] < 2*pole[2] || luminance(away) > .2*luminance(pole) || luminance(below) > .0015 {
		t.Errorf("toward the pole %v, away from it %v, on the ground %v", pole, away, below)
	}
	// Its light is the same for the same time, moves with it, and follows
	// the controls.
	s.band(0, 13)
	first := s.hdr()
	s.draw()
	if !slices.Equal(first, s.hdr()) {
		t.Error("it flickers while its time stands still")
	}
	a.Time += 4
	s.draw()
	if slices.Equal(first, s.hdr()) {
		t.Error("it does not move")
	}
	a.Time -= 4
	a.Pole = mgl32.Vec2{0, 2}
	if turned := around(180, 13); math.Abs(float64(turned[1]/pole[1]-1)) > .25 {
		t.Errorf("with the pole behind there is %v, before %v", turned, pole)
	}
	a.Pole = mgl32.Vec2{}
	a.Color, a.Strength = mgl32.Vec3{0, 0, 1}, 2
	if blue := around(0, 13); blue[2] < 10*blue[1] || blue[2] < .012 {
		t.Errorf("a blue one is %v", blue)
	}
	// It lights the scene by way of the capture of the sky.
	floor, err := s.r.CreateMaterial(&gfx.MaterialDesc{Label: "floor", Params: gfx.MaterialParams{BaseColor: mgl32.Vec4{1, 1, 1, 1}, Roughness: 1}})
	if err != nil {
		t.Fatal(err)
	}
	s.p.Instances = []gfx.Instance{{Mesh: s.mesh(testscene.CubeMesh()), Material: floor, Color: mgl32.Vec4{1, 1, 1, 1}, Transform: placed(mgl32.Vec3{0, -.5, 0}, mgl32.Vec3{100, 1, 100})}}
	a.Color, a.Distance = mgl32.Vec3{0, 1, 0}, 20
	s.settle(3)
	if lit := s.band(0, -60); lit[1] < .004 || lit[1] < 2*lit[0] {
		t.Errorf("the ground under it is %v", lit)
	}
	a.Strength = 0
	s.settle(2)
	if c := s.band(0, 13); luminance(c) > .0015 {
		t.Errorf("without strength there is %v", c)
	}
	a.Strength = -1
	if err := s.r.Render(s.p); err == nil {
		t.Error("a strength below 0")
	}
}

// Daylight hides it.
func TestAuroraByDay(t *testing.T) {
	s := airStage(t, 30)
	s.p.Environment.Aurora = gfx.Aurora{Strength: 1, Distance: 100}
	for _, e := range []struct {
		up float64
		on bool
	}{{40, false}, {0, false}, {-12, true}} {
		s.p.Sun = gfx.DirectionalLight{Direction: aim(90, e.up).Mul(-1), Color: mgl32.Vec3{2, 2, 2}}
		s.draw()
		if s.r.aurora.on != e.on {
			t.Errorf("with the sun at %v degrees it shows: %v", e.up, s.r.aurora.on)
		}
	}
}
