package surfaces

import (
	"testing"

	"github.com/go-gl/mathgl/mgl32"
)

func TestStemContact(t *testing.T) {
	root := mgl32.Vec2{3, -7}
	rest := mgl32.Translate3D(root[0], .3, root[1]).Mul4(mgl32.HomogRotate3DY(1.3)).Mul4(mgl32.Scale3D(.4, .61, .8))
	feet := []mgl32.Vec2{{3.1, -7}, {2.7, -7}}
	var stem StemBend
	for range 30 {
		stem.Step(1.0/60, root, feet, .5)
	}
	bent := stem.Transform(rest, .8)
	if bent[4] > -.32 || bent[6] != 0 || bent.Col(3) != rest.Col(3) {
		t.Fatalf("expected tilt away from nearer foot at a fixed root, got %v", bent)
	}
	for i := range 3 {
		for j := range 3 {
			if mgl32.Abs(bent.Col(i).Dot(bent.Col(j))-rest.Col(i).Dot(rest.Col(j))) > 1e-6 {
				t.Fatal("contact changed the shape")
			}
		}
	}
	stem.Step(0, root, nil, .5)
	if stem.Transform(rest, .8) != bent {
		t.Fatal("paused plant moved")
	}
	stem.Step(1.0/60, root, nil, .5)
	if release := stem.Transform(rest, .8); release[4] <= bent[4] || release[4] >= 0 {
		t.Fatal("expected gradual release", release)
	}
	stem.Step(.17, root, nil, .5)
	if stem.Transform(rest, .8)[4] <= 0 {
		t.Fatal("no rebound")
	}
	for range 90 {
		stem.Step(1.0/60, root, nil, .5)
	}
	if stem != (StemBend{}) || stem.Transform(rest, .8) != rest {
		t.Fatal("stem did not sleep")
	}
}

func TestStemTickRateAndLimits(t *testing.T) {
	root := mgl32.Vec2{1, 4}
	feet := []mgl32.Vec2{root}
	var a, b StemBend
	a.Step(.18, root, feet, .5)
	for range 18 {
		b.Step(.01, root, feet, .5)
	}
	if a.Lean.Sub(b.Lean).Len() > 1e-6 || a.Velocity.Sub(b.Velocity).Len() > 1e-5 {
		t.Fatal("tick subdivision changed response", a, b)
	}
	rest := mgl32.Ident4()
	if tr := b.Transform(rest, .6); !(tr[4] > .56 && tr[4] < .565 && tr[5] > .825) {
		t.Fatal("full contact overbent or singular", tr)
	}
	var idle StemBend
	idle.Step(1, root, feet, 0)
	idle.Step(1, root, []mgl32.Vec2{{1.5, 4}}, .5)
	if idle != (StemBend{}) {
		t.Fatal("contact beyond reach")
	}
}
