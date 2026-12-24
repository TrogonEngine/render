package surfaces

import (
	"math"
	"slices"
	"testing"

	"github.com/go-gl/mathgl/mgl32"
	"github.com/trogonengine/core/contracts/gfx"
)

func TestTubeFrames(t *testing.T) {
	for _, loop := range []bool{false, true} {
		path := []vec{{0, 0, 0}, {1, 0, 0}, {2, 0, 0}, {3, .25, .3}, {2, 2, 1}, {0, 2, -.4}, {-.25, 1, -.7}}
		tube := Tube{Path: path, Closed: loop, Radius: .08, Sides: 10, Color: vec{.8, .65, .41}}
		m := gfx.MeshData{Format: gfx.MeshPosNormalUVTangentUV1Color}
		if err := tube.AppendTo(&m); err != nil {
			t.Fatal(err)
		}
		vertex := func(i int) []float32 { return m.Vertices[i*18:][:18] }
		same := func(a, b []float32) bool { return slices.Equal(a[:6], b[:6]) && slices.Equal(a[8:], b[8:]) }
		rows := len(path)
		if loop {
			rows++
		}
		for i := range rows {
			for j := range tube.Sides + 1 {
				v := vertex(i*11 + j)
				p, n, u := vec(v[:3]), vec(v[3:6]), vec(v[8:11])
				if !(mgl32.Abs(n.Len()-1) < 1e-5 && mgl32.Abs(u.Len()-1) < 1e-5 && mgl32.Abs(n.Dot(u)) < 1e-5 && v[11] == -1 && p.Sub(path[i%len(path)]).Sub(n.Mul(tube.Radius)).Len() < 1e-5) {
					t.Fatal(i, j, "bad frame", v)
				}
				if vec(v[14:17]) != tube.Color || v[17] != 1 {
					t.Fatal("lost colour")
				}
				if j == tube.Sides && (!same(v, vertex(i*11)) || mgl32.Abs(v[7]-2*math.Pi*tube.Radius) > 1e-5) {
					t.Fatal("split radial seam")
				}
				if i == len(path) && (!same(v, vertex(j)) || v[6] <= vertex((i-1)*11 + j)[6]) {
					t.Fatal("split path seam")
				}
			}
		}
		if len(m.Indices) != (rows-1)*60 || len(m.LODs) != 1 || len(m.LODs[0].Indices)*2 != len(m.Indices) || m.LODs[0].Error <= 0 {
			t.Fatal("wrong detail levels")
		}
		for _, level := range [][]uint32{m.Indices, m.LODs[0].Indices} {
			for i := 0; i < len(level); i += 3 {
				a, b, c := vertex(int(level[i])), vertex(int(level[i+1])), vertex(int(level[i+2]))
				n := vec(b[:3]).Sub(vec(a[:3])).Cross(vec(c[:3]).Sub(vec(a[:3])))
				if !(n.Dot(vec(a[3:6])) > 0) {
					t.Fatal("inverted triangle", i)
				}
			}
		}
	}
}

func TestTubeBatch(t *testing.T) {
	m := gfx.MeshData{Format: gfx.MeshPosNormalUVTangent, Vertices: make([]float32, 36), Indices: []uint32{0, 1, 2}}
	tube := Tube{Path: []vec{{}, {0, 0, 1}}, Radius: .02, Sides: 8}
	if err := tube.AppendTo(&m); err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(m.LODs[0].Indices[:3], m.Indices[:3]) || m.Indices[3] != 3 || m.LODs[0].Indices[3] != 3 || len(m.Vertices) != (3+18)*12 {
		t.Fatal("lost existing triangles")
	}
	for _, bad := range []Tube{
		{Path: tube.Path, Radius: .02, Sides: 8, Closed: true},
		{Path: []vec{{}, {}, {0, 0, 1}}, Radius: .02, Sides: 8},
		{Path: []vec{{}, {0, 1, 1}, {}}, Radius: .02, Sides: 8},
		{Path: []vec{{}, {0, 1, float32(math.NaN())}}, Radius: .02, Sides: 8},
		{Path: tube.Path, Radius: .02, Sides: 7},
		{Path: tube.Path, Radius: 0, Sides: 8},
	} {
		if bad.AppendTo(&m) == nil || len(m.Vertices) != 21*12 || len(m.Indices) != 51 || len(m.LODs[0].Indices) != 27 {
			t.Fatal("accepted invalid tube or modified mesh", bad)
		}
	}
}
