package dynamicgi

import (
	"testing"

	"github.com/go-gl/mathgl/mgl32"
	"github.com/trogonengine/core/contracts/gfx"
)

// An area light lights the probes from its front, by the cosine of its
// face, and from both sides when two-sided; a larger one is dimmer close
// up, as its light spreads, and as bright as a point light far away.
func TestAreaLightProbes(t *testing.T) {
	g := newGrid(t, 1)
	wall := []Surface{{Center: vec{-2, 0, 0}, U: vec{0, 2, 0}, V: vec{0, 0, 2}, Albedo: vec{1, 1, 1}}}
	draw := func(l gfx.Light) float32 {
		t.Helper()
		if left, err := g.Update(wall, []gfx.Light{l}, 1); left != 0 || err != nil {
			t.Fatal(left, err)
		}
		return receiver(g.Volume().SH[0], vec{-1, 0, 0})[0]
	}
	point := gfx.Light{Position: vec{-1, 0, 0}, Color: vec{1, 1, 1}, Intensity: 10, Range: 4}
	disc := point
	disc.Type, disc.Direction, disc.Width = gfx.LightDisc, vec{-1, 0, 0}, .2
	p, d := draw(point), draw(disc)
	if p <= 0 || d <= p*.5 || d > p {
		t.Fatalf("point %v, small disc facing the wall %v", p, d)
	}
	disc.Width = 2
	if big := draw(disc); big >= d*.9 || big <= 0 {
		t.Errorf("a 2 m disc %v, a 0.2 m one %v", big, d)
	}
	rect := disc
	rect.Type, rect.Width, rect.Height = gfx.LightRect, .2, .2
	if r := draw(rect); r <= p*.5 || r > p {
		t.Errorf("small square %v, point %v", r, p)
	}
	back := rect
	back.Direction = vec{1, 0, 0}
	if b := draw(back); b != 0 {
		t.Errorf("one-sided light facing away: %v", b)
	}
	back.TwoSided = true
	if b, r := draw(back), draw(rect); b < r*.999 || b > r*1.001 {
		t.Errorf("two-sided light facing away %v, facing the wall %v", b, r)
	}
	// Tilted 60 degrees, half as much light reaches the wall's centre.
	tilt := rect
	tilt.Direction = vec{-.5, .8660254, 0}
	if l, r := draw(tilt), draw(rect); l < r*.3 || l > r*.7 {
		t.Errorf("tilted %v, facing %v", l, r)
	}
	bad := rect
	bad.Width = -1
	if _, err := g.Update(wall, []gfx.Light{bad}, 1); err == nil {
		t.Error("accepted a negative width")
	}
}

// The scene's path tracer takes area lights too, as the grid does.
func TestSceneAreaLight(t *testing.T) {
	p, src := room()
	src.Materials[2].Params.Emissive = vec{}
	p.Lights = []gfx.Light{{Type: gfx.LightRect, Position: vec{0, .4, 0}, Direction: vec{0, -1, 0}, Color: vec{1, 1, 1},
		Intensity: 2, Range: 3, Width: .5, Height: .5}}
	s := sceneForTest(t, 1)
	if left, err := s.Update(&p, src, 3); err != nil || left != 0 {
		t.Fatal(left, err)
	}
	lit := s.Volume().SH[1][0][0]
	if lit <= .125 {
		t.Fatalf("area light gave the probe %v", lit)
	}
	p.Lights[0].Direction = mgl32.Vec3{0, 1, 0}
	if _, err := s.Update(&p, src, 3); err != nil {
		t.Fatal(err)
	}
	// Facing the ceiling it lights it, and the probe sees it bounce back,
	// though less than the floor it faced.
	if up := s.Volume().SH[1][0][0]; up <= .125 {
		t.Fatalf("area light facing up gave the probe %v, facing down %v", up, lit)
	}
}
