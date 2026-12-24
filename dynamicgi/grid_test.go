package dynamicgi

import (
	"math"
	"slices"
	"testing"

	"github.com/go-gl/mathgl/mgl32"
	"github.com/trogonengine/core/contracts/gfx"
)

type vec = mgl32.Vec3

func newGrid(t *testing.T, n int) *Grid {
	t.Helper()
	g, err := New(gfx.IrradianceVolume{Min: vec{-.2, 0, 0}, Max: vec{.2, 0, 0}, Res: [3]int{n, 1, 1}}, 512)
	if err != nil {
		t.Fatal(err)
	}
	return g
}

func receiver(c coefficients, n vec) vec {
	var result vec
	for k := range 3 {
		result[k] = max(0, .282095*c[0][k]+.488603*(n[1]*c[1][k]+n[2]*c[2][k]+n[0]*c[3][k]))
	}
	return result
}

func TestMovingLight(t *testing.T) {
	g := newGrid(t, 1)
	walls := []Surface{
		{Center: vec{-2, 0, 0}, U: vec{0, 2, 0}, V: vec{0, 0, 2}, Albedo: vec{1, 0, 0}},
		{Center: vec{2, 0, 0}, U: vec{0, 2, 0}, V: vec{0, 0, 2}, Albedo: vec{0, 0, 1}},
	}
	light := gfx.Light{Position: vec{-1, 0, 0}, Color: vec{1, 1, 1}, Intensity: 10, Range: 2.5}
	draw := func() vec {
		t.Helper()
		if left, err := g.Update(walls, []gfx.Light{light}, 1); left != 0 || err != nil {
			t.Fatal(left, err)
		}
		return receiver(g.Volume().SH[0], vec{0, 0, 1})
	}
	if c := draw(); c[0] < .03 || c[2] != 0 {
		t.Fatal("red", c)
	}
	first := g.Volume()
	if receiver(first.SH[0], vec{1, 0, 0})[0] >= receiver(first.SH[0], vec{-1, 0, 0})[0] {
		t.Fatal("incorrect directional basis")
	}
	light.Position[0] = 1
	if c := draw(); c[2] < .03 || c[0] != 0 {
		t.Fatal("blue", c)
	}
	if first.SH[0][0][2] != 0 || first == g.Volume() {
		t.Fatal("mutated earlier packet")
	}
	// Block only the return path. The light is between the blocker and the wall.
	walls = append(walls, Surface{Center: vec{.5, 0, 0}, U: vec{0, 3, 0}, V: vec{0, 0, 3}})
	if c := draw(); c != (vec{}) {
		t.Fatal("light leaked past opaque occluder", c)
	}
	walls[2].Center[1] = 10
	if c := draw(); c[2] < .03 {
		t.Fatal("blocked after motion", c)
	}
	light.Type = gfx.LightSpot
	light.Direction = vec{-1, 0, 0}
	if c := draw(); c != (vec{}) {
		t.Fatal("spot backlight", c)
	}
	light.Direction = vec{1, 0, 0}
	if c := draw(); c[2] <= 0 {
		t.Fatal("unlit spot", c)
	}
	walls = nil
	if c := draw(); c != (vec{}) {
		t.Fatal("direct light leaked into probes", c)
	}
}

func TestShadowRay(t *testing.T) {
	// The lamp and blocker are outside the probe's view of the wall.
	wall := Surface{Center: vec{0, 0, 2}, U: vec{.6, 0, 0}, V: vec{0, .6, 0}, Albedo: vec{1, 1, 1}}
	blocker := Surface{Center: vec{1, 0, 1}, U: vec{.4, 0, 0}, V: vec{0, .4, 0}}
	lamp := gfx.Light{Position: vec{2, 0, 0}, Color: vec{1, 1, 1}, Intensity: 100}
	g := newGrid(t, 1)
	for _, surfaces := range [][]Surface{{wall}, {wall, blocker}} {
		if _, err := g.Update(surfaces, []gfx.Light{lamp}, 1); err != nil {
			t.Fatal(err)
		}
		if lit := g.Volume().SH[0][0][0] > 0; lit != (len(surfaces) == 1) {
			t.Fatal(len(surfaces), g.Volume().SH)
		}
	}
}

func TestUniformEmission(t *testing.T) {
	var walls []Surface
	for axis := range 3 {
		var u, v vec
		u[(axis+1)%3], v[(axis+2)%3] = 1, 1
		for _, sign := range []float32{-1, 1} {
			var center vec
			center[axis] = sign
			walls = append(walls, Surface{Center: center, U: u, V: v, Emission: vec{.25, 1, 2}})
		}
	}
	g := newGrid(t, 1)
	if _, err := g.Update(walls, nil, 1); err != nil {
		t.Fatal(err)
	}
	for _, normal := range []vec{{0, 1, 0}, {1, 0, 0}, {0, 0, -1}} {
		if got := receiver(g.Volume().SH[0], normal); got.Sub(walls[0].Emission).Len() > .002 {
			t.Fatal(normal, got)
		}
	}
}

func TestBudgetAndBaseLighting(t *testing.T) {
	base := gfx.IrradianceVolume{Res: [3]int{4, 1, 1}, Max: vec{1, 0, 0}, SH: make([]coefficients, 4)}
	base.SH[0][0][2] = 1
	g, err := New(base, 32)
	if err != nil {
		t.Fatal(err)
	}
	base.SH[0][0][2] = 5
	env := gfx.Environment{Irradiance: g.Volume()}
	panels := []Surface{{Center: vec{0, 1, 0}, U: vec{3, 0, 0}, V: vec{0, 0, 3}}}
	for i := range 4 {
		panels[0].Emission[1]++
		if left, err := g.Update(panels, nil, 1); err != nil || left != 3 {
			t.Fatal(left, err)
		}
		if g.Volume().SH[i][0][1] <= 0 || g.Volume().Version != uint64(i+1) {
			t.Fatal("starved probe", i)
		}
	}
	if left, err := g.Update(panels, nil, 4); err != nil || left != 0 {
		t.Fatal(left, err)
	}
	last := g.Volume()
	if _, err := g.Update(panels, nil, 2); err != nil || last != g.Volume() {
		t.Fatal("static frame changed", err)
	}
	if _, err := g.Update(nil, nil, 4); err != nil || !slices.Equal(g.Volume().SH, env.Irradiance.SH) || g.Volume().SH[0][0][2] != 1 {
		t.Fatal("base lighting changed", err)
	}
}

func TestValidation(t *testing.T) {
	for _, bad := range []gfx.IrradianceVolume{
		{}, {Res: [3]int{math.MaxInt, 1, 1}},
		{Res: [3]int{1, 1, 1}, Max: vec{float32(math.NaN()), 0, 0}},
		{Res: [3]int{1, 1, 1}, SH: []coefficients{}},
	} {
		if _, err := New(bad, 16); err == nil {
			t.Fatal("bad grid accepted", bad)
		}
	}
	g := newGrid(t, 1)
	old := g.Volume()
	for _, bad := range []Surface{{}, {U: vec{1, 0, 0}, V: vec{2, 0, 0}}, {U: vec{1, 0, 0}, V: vec{0, 1, 0}, Albedo: vec{1.5, 0, 0}}} {
		if _, err := g.Update([]Surface{bad}, nil, 1); err == nil {
			t.Fatal("bad surface accepted", bad)
		}
	}
	if _, err := g.Update(nil, []gfx.Light{{Intensity: float32(math.Inf(1))}}, 1); err == nil {
		t.Fatal("bad light accepted")
	}
	if _, err := g.Update(nil, nil, 0); err == nil || g.Volume() != old {
		t.Fatal("invalid update published")
	}
}

func TestNonnegativeDirectionalBounce(t *testing.T) {
	g := newGrid(t, 1)
	patch := Surface{Center: vec{0, 0, 2}, U: vec{.5, 0, 0}, V: vec{0, .5, 0}, Emission: vec{5, .1, .03}}
	if _, err := g.Update([]Surface{patch}, nil, 1); err != nil {
		t.Fatal(err)
	}
	c := g.Volume().SH[0]
	for channel := range 3 {
		amp := vec{c[1][channel], c[2][channel], c[3][channel]}.Len()
		if c[0][channel] <= 0 || amp <= 0 || math.Sqrt(3)*float64(amp) > float64(c[0][channel])+1e-6 {
			t.Fatalf("negative lobe in channel %d: %v", channel, c)
		}
	}
}

func TestSphereBounceAndShadow(t *testing.T) {
	s := Surface{Center: vec{0, 0, 2}, Radius: .75, Albedo: vec{1, 1, 1}}
	light := gfx.Light{Position: vec{2, 0, 0}, Color: vec{1, 1, 1}, Intensity: 10}
	trace := func(surfaces ...Surface) float32 {
		t.Helper()
		faces, lamps, err := prepare(surfaces, []gfx.Light{light})
		if err != nil {
			t.Fatal(err)
		}
		return radiance(vec{}, vec{0, 0, 1}, faces, lamps)[0]
	}
	if trace(s) <= 0 {
		t.Fatal("front-facing sphere did not bounce light")
	}
	blocker := Surface{Center: vec{1, 0, .625}, Radius: .2}
	if trace(s, blocker) != 0 {
		t.Fatal("lamp shining through sphere")
	}
	blocker.Center = vec{0, 0, .5}
	if trace(s, blocker) != 0 {
		t.Fatal("return path passed through opaque sphere")
	}
}
