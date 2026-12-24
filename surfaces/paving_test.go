package surfaces

import (
	"math"
	"testing"

	"github.com/go-gl/mathgl/mgl32"
)

func TestPaving(t *testing.T) {
	stones := []Paver{
		{Corners: [4]mgl32.Vec2{{0, 0}, {0, 1}, {.5, 1}, {.5, 0}}, Rise: .01, Bevel: .02, Color: vec{1, .9, .8}},
		{Corners: [4]mgl32.Vec2{{.51, 0}, {.55, .89}, {1, .95}, {.99, .06}}, Rise: .014, Bevel: .027, Color: vec{.3, .2, .1}, UVOffset: mgl32.Vec2{.4, .7}},
	}
	m, err := Paving("test", stones)
	if err != nil {
		t.Fatal(err)
	}
	if len(m.LODs) != 1 || m.LODs[0].Error != stones[1].Rise || len(m.Indices) != 60 || len(m.LODs[0].Indices) != 12 {
		t.Fatal("incorrect paving levels")
	}
	step := m.Format.Floats()
	point := func(i uint32) vec {
		k := int(i) * step
		return vec(m.Vertices[k : k+3])
	}
	for _, level := range [][]uint32{m.Indices, m.LODs[0].Indices} {
		for i := 0; i < len(level); i += 3 {
			a, b, c := point(level[i]), point(level[i+1]), point(level[i+2])
			if !(b.Sub(a).Cross(c.Sub(a))[1] > 0) {
				t.Fatal("collapsed or inverted paving triangle", a, b, c)
			}
		}
	}
	for i, stone := range stones {
		for j, corner := range stone.Corners {
			p := point(uint32(12*i + j))
			edge := stone.Corners[(j+1)%4].Sub(corner).Normalize()
			inset := edge[1]*(p[0]-corner[0]) - edge[0]*(p[2]-corner[1])
			if mgl32.Abs(inset-stone.Bevel) > 1e-6 {
				t.Fatal("inconsistent bevel", i, j, inset)
			}
			far := point(uint32(12*i + 8 + j))
			if far != (vec{corner[0], stone.Rise, corner[1]}) {
				t.Fatal("distant stone moved", far)
			}
		}
	}
	for i := 0; i < len(m.Vertices); i += step {
		v := m.Vertices[i:]
		n, tangent := vec(v[3:6]), vec(v[8:11])
		if !(mgl32.Abs(n.Len()-1) < 1e-5 && mgl32.Abs(tangent.Len()-1) < 1e-5 && mgl32.Abs(tangent.Dot(n)) < 1e-5 && v[11] == -1) {
			t.Fatal("invalid tangent basis", n, tangent)
		}
	}
}

func TestPavingRejectsInvalidStones(t *testing.T) {
	if _, err := Paving("", nil); err == nil {
		t.Fatal("accepted empty paving")
	}
	for _, change := range []func(*Paver){
		func(p *Paver) { p.Corners[1] = p.Corners[0] },
		func(p *Paver) { p.Corners[2] = mgl32.Vec2{.2, .2} },
		func(p *Paver) { p.Corners[1], p.Corners[3] = p.Corners[3], p.Corners[1] },
		func(p *Paver) { p.Bevel = .51 },
		func(p *Paver) { p.Bevel = math.SmallestNonzeroFloat32 },
		func(p *Paver) { p.Color[2] = float32(math.NaN()) },
		func(p *Paver) { p.Corners[1][0] = float32(math.Inf(1)) },
		func(p *Paver) { p.Rise = 0 },
	} {
		p := Paver{Corners: [4]mgl32.Vec2{{0, 0}, {0, 1}, {1, 1}, {1, 0}}, Rise: .01, Bevel: .01}
		change(&p)
		if _, err := Paving("", []Paver{p}); err == nil {
			t.Fatal("accepted invalid stone", p)
		}
	}
}
