package render

import (
	"math"
	"slices"
	"testing"

	"github.com/go-gl/mathgl/mgl32"
	"github.com/trogonengine/core/contracts/gfx"
)

func TestPalmCrown(t *testing.T) {
	const fronds, pairs, segments = 18, 19, 6
	near, err := PalmCrown(17, fronds, pairs)
	if err != nil {
		t.Fatal(err)
	}
	far, err := PalmCrownCards(17, fronds, segments)
	if err != nil {
		t.Fatal(err)
	}
	again, _ := PalmCrown(17, fronds, pairs)
	if !slices.Equal(near.Vertices, again.Vertices) || !slices.Equal(near.Indices, again.Indices) {
		t.Fatal("unstable crown")
	}
	if len(near.Indices) != fronds*pairs*8*3 || len(far.Indices) != fronds*segments*4*3 {
		t.Fatal("unexpected palm budget")
	}
	pos := func(m *gfx.MeshData, i int) mgl32.Vec3 { return mgl32.Vec3(m.Vertices[i*12 : i*12+3]) }
	for _, m := range []*gfx.MeshData{near, far} {
		for j := 0; j < len(m.Vertices); j += 12 {
			v := m.Vertices[j : j+12]
			n, tan := mgl32.Vec3(v[3:6]), mgl32.Vec3(v[8:11])
			if !(math.Abs(float64(n.Len()-1)) < 1e-5 && math.Abs(float64(tan.Len()-1)) < 1e-5 && math.Abs(float64(n.Dot(tan))) < 1e-5 && v[6] >= 0 && v[6] <= 1 && v[7] >= 0 && v[7] <= 1) {
				t.Fatal("invalid frame or wind weight", v)
			}
		}
		for i := 0; i < len(m.Indices); i += 3 {
			a, b, c := pos(m, int(m.Indices[i])), pos(m, int(m.Indices[i+1])), pos(m, int(m.Indices[i+2]))
			if !(b.Sub(a).Cross(c.Sub(a)).LenSqr() > 1e-15) {
				t.Fatal("degenerate blade", i)
			}
		}
	}
	for i := range fronds {
		end := (i+1)*(2+8*pairs) - 8
		tip := pos(near, end).Add(pos(near, end+1)).Mul(.5)
		if tip.Sub(pos(far, (i+1)*(segments+1)*3-2)).Len() > 1e-5 {
			t.Fatal("frond tip moved at distance", i)
		}
	}
	if _, err := PalmCrown(0, 100, 2); err == nil {
		t.Fatal("unbounded geometry")
	}
}

func TestPalmLeafletLighting(t *testing.T) {
	const fronds, pairs = 21, 47
	m, err := PalmCrown(437, fronds, pairs)
	if err != nil {
		t.Fatal(err)
	}
	stride := m.Format.Floats()
	at := func(index uint32) []float32 {
		i := int(index) * stride
		return m.Vertices[i : i+stride]
	}
	tips := 0
	for i := 0; i < len(m.Indices); i += 3 {
		k := m.Indices[i:]
		c := at(k[2])
		if c[6] != 0 && c[6] != 1 {
			continue
		}
		tips++
		a, b := at(k[0]), at(k[1])
		p, q, r := mgl32.Vec3(a[:3]), mgl32.Vec3(b[:3]), mgl32.Vec3(c[:3])
		face := q.Sub(p).Cross(r.Sub(p)).Normalize()
		end := mgl32.Vec3(c[3:6])
		if !(face.Dot(end) > 0 && end.Sub(mgl32.Vec3(a[3:6])).Len() > .001) {
			t.Fatal("leaflet tip normal must follow its curl on both sides", i/3)
		}
		if a[7] != b[7] || c[7] < a[7] {
			t.Fatal("blade twists or loses wind weight at its tip", i/3)
		}
	}
	if tips != fronds*pairs*2 {
		t.Fatal("missing palm leaflets", tips)
	}
}
