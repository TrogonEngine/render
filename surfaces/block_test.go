package surfaces

import (
	"math"
	"testing"

	"github.com/go-gl/mathgl/mgl32"
	"github.com/trogonengine/core/contracts/gfx"
)

func TestRoundedBlocks(t *testing.T) {
	var m gfx.MeshData
	m.Format = gfx.MeshPosNormalUVTangentUV1Color
	for i := range 2 {
		b := RoundedBlock{Center: vec{2 * float32(i), .3, -1}, Half: vec{.67, .3, .4}, Radius: .04 * float32(i+1), Color: vec{.48, .64, .75}, UVOffset: mgl32.Vec2{.6, .2}}
		first := len(m.Vertices)
		if err := b.AppendTo(&m); err != nil {
			t.Fatal(err)
		}
		for j := first; j < len(m.Vertices); j += m.Format.Floats() {
			v := m.Vertices[j:]
			d := vec(v[:3]).Sub(b.Center)
			n, tangent := vec(v[3:6]), vec(v[8:11])
			if !(mgl32.Abs(n.Len()-1) < .0001 && mgl32.Abs(tangent.Len()-1) < .0001 && mgl32.Abs(n.Dot(tangent)) < .0001 && n.Dot(d) > 0) {
				t.Fatal("invalid surface frame", d, n, tangent)
			}
			for axis, x := range d {
				if mgl32.Abs(x) > b.Half[axis]+1e-6 {
					t.Fatal("bevel outside block", d)
				}
			}
			if vec(v[14:17]) != b.Color || v[17] != 1 || v[6] < b.UVOffset[0]-.671 || v[7] > b.UVOffset[1]+.671 {
				t.Fatal("lost tint or UV offset", v)
			}
		}
	}
	if len(m.LODs) != 1 || mgl32.Abs(m.LODs[0].Error-.08*(float32(math.Sqrt(3))-1)) > 1e-6 || len(m.LODs[0].Indices) != 2*36 || len(m.Indices) != 2*6*9*6 {
		t.Fatal("invalid simplified level")
	}
	stride := m.Format.Floats()
	for _, indices := range [][]uint32{m.Indices, m.LODs[0].Indices} {
		for i := 0; i < len(indices); i += 3 {
			get := func(j int) []float32 { return m.Vertices[int(indices[i+j])*stride:] }
			v := get(0)
			a, b, c := vec(v[:3]), vec(get(1)[:3]), vec(get(2)[:3])
			if !(b.Sub(a).Cross(c.Sub(a)).Dot(vec(v[3:6])) > 0) {
				t.Fatal("inverted face", i)
			}
			for _, p := range []vec{a, b, c} {
				if (p[0] > 1) != (i >= len(indices)/2) {
					t.Fatal("mixed two blocks", i)
				}
			}
		}
	}
}

func TestRoundedBlockValidation(t *testing.T) {
	b := RoundedBlock{Half: vec{1, .5, .3}, Radius: .08}
	m := gfx.MeshData{Format: gfx.MeshPosNormalUVTangent}
	if err := b.AppendTo(&m); err != nil {
		t.Fatal(err)
	}
	if len(m.Vertices) != 120*gfx.MeshFullVertexFloats {
		t.Fatal("incorrect compact stride")
	}
	for _, bad := range []float32{0, -1, .3, 1, float32(math.NaN()), float32(math.Inf(1))} {
		b.Radius = bad
		if err := b.AppendTo(&m); err == nil || len(m.Indices) != 324 || len(m.LODs[0].Indices) != 36 {
			t.Fatal("invalid radius modified mesh", bad)
		}
	}
	b.Radius = .02
	b.Center[0] = float32(math.Inf(1))
	if b.AppendTo(&m) == nil {
		t.Fatal("nonfinite centre")
	}
	if b.AppendTo(nil) == nil || b.AppendTo(&gfx.MeshData{}) == nil {
		t.Fatal("bad destination")
	}
}
