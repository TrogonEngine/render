package render

import (
	"math"
	"slices"
	"testing"

	"github.com/go-gl/mathgl/mgl32"
)

func TestHangingVine(t *testing.T) {
	for _, bad := range [][2]int{{0, 2}, {17, 2}, {1, 1}, {4, 65}} {
		if _, err := HangingVine(1, bad[0], bad[1]); err == nil {
			t.Fatal("invalid vine dimensions", bad)
		}
	}
	a, err := HangingVine(12, 4, 12)
	if err != nil {
		t.Fatal(err)
	}
	b, _ := HangingVine(12, 4, 12)
	if !slices.Equal(a.Vertices, b.Vertices) || !slices.Equal(a.Indices, b.Indices) {
		t.Fatal("nondeterministic vine")
	}
	if len(a.Indices) > 4*12*12*3 {
		t.Fatal("vine budget exceeded")
	}
	pos := func(i uint32) mgl32.Vec3 { return mgl32.Vec3(a.Vertices[12*i : 12*i+3]) }
	for j := 0; j < len(a.Vertices); j += 12 {
		v := a.Vertices[j:][:12]
		n, tan := mgl32.Vec3(v[3:6]), mgl32.Vec3(v[8:11])
		if !(math.Abs(float64(n.Len()-1)) < 1e-4 && math.Abs(float64(tan.Len()-1)) < 1e-4 && math.Abs(float64(n.Dot(tan))) < 1e-4 && v[7] >= 0 && v[7] <= 1) {
			t.Fatal("invalid blade", v)
		}
	}
	for i := 0; i < len(a.Indices); i += 3 {
		p, q, r := pos(a.Indices[i]), pos(a.Indices[i+1]), pos(a.Indices[i+2])
		if !(q.Sub(p).Cross(r.Sub(p)).LenSqr() > 1e-17) {
			t.Fatal("collapsed triangle", i)
		}
	}
}
