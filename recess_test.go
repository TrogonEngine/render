package render

import (
	"math"
	"testing"

	"github.com/go-gl/mathgl/mgl32"
)

func TestRecessedDisplay(t *testing.T) {
	for _, v := range []float32{-1, 0, float32(math.NaN()), float32(math.Inf(1))} {
		if _, err := RecessedDisplay(3, 2, v, 4); err == nil {
			t.Fatalf("accepted depth %g", v)
		}
	}
	m, err := RecessedDisplay(3, 2, 1, 4)
	if err != nil {
		t.Fatal(err)
	}
	if len(m.Indices) < 30 {
		t.Fatal("missing return walls")
	}
	for i := 0; i < len(m.Vertices); i += 12 {
		v := m.Vertices[i:]
		if mgl32.Abs(v[6]-(.5+v[0]*4/(3*(4-v[2])))) > 1e-5 || mgl32.Abs(v[7]-(.5-v[1]*4/(2*(4-v[2])))) > 1e-5 {
			t.Fatalf("incorrect projection at %v", v[:8])
		}
	}
	for i := 0; i < len(m.Indices); i += 3 {
		vertex := func(k int) []float32 { return m.Vertices[12*m.Indices[k]:] }
		v := vertex(i)
		a, b, c := mgl32.Vec3(v[:3]), mgl32.Vec3(vertex(i + 1)[:3]), mgl32.Vec3(vertex(i + 2)[:3])
		mid := a.Add(b).Add(c).Mul(1.0 / 3)
		u := (v[6] + vertex(i + 1)[6] + vertex(i + 2)[6]) / 3
		w := (v[7] + vertex(i + 1)[7] + vertex(i + 2)[7]) / 3
		if mgl32.Abs(u-(.5+mid[0]*4/(3*(4-mid[2])))) > .0005 || mgl32.Abs(w-(.5-mid[1]*4/(2*(4-mid[2])))) > .0005 {
			t.Fatalf("projection off by more than half a texel at 1K in triangle %d", i/3)
		}
		n := mgl32.Vec3(v[3:6])
		if b.Sub(a).Cross(c.Sub(a)).Dot(n) <= 0 || n.Dot(mgl32.Vec3{0, 0, 1}.Sub(a)) <= 0 {
			t.Fatal("outward facing triangle", i)
		}
	}
}
