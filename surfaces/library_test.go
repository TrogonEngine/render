package surfaces

import (
	"testing"

	"github.com/trogonengine/core/contracts/gfx"
)

func TestSets(t *testing.T) {
	for _, kind := range Library {
		s, err := Generate(kind, 64)
		if err != nil {
			t.Fatal(err)
		}
		for _, tex := range []*gfx.TextureData{&s.Color, &s.Normal, &s.Packed} {
			if len(tex.Mips) != 7 || len(tex.Mips[6]) != 4 {
				t.Fatal(kind)
			}
		}
	}
}
func TestLightmap(t *testing.T) {
	m := gfx.MeshData{Format: gfx.MeshPosNormalUVTangentUV1Color, Indices: []uint32{0, 1, 2, 0, 2, 3}}
	for _, t := range []uv{{0, 0}, {1, 0}, {1, 1}, {0, 1}} {
		m.Vertices = append(m.Vertices, t[0], t[1], 0, 0, 0, 1, t[0], t[1], 1, 0, 0, 1, t[0], t[1], 1, 1, 1, 1)
	}
	s, err := Inspect(&m, true, 16, 16)
	if err != nil || s.TexelsPerMetre != 16 {
		t.Fatal(s, err)
	}
	fn := func(p, n vec) (vec, vec) { return p.Mul(2), n }
	a, err := BakeLightmap(&m, 16, fn)
	if err != nil {
		t.Fatal(err)
	}
	if a.Direction.Mips[0][2] != 255 || a.Energy.Mips[0][3] == 0 {
		t.Fatal("missing energy or direction")
	}
	m.Indices = append(m.Indices, 0, 1, 2)
	if _, err = BakeLightmap(&m, 16, fn); err == nil {
		t.Fatal("overlap accepted")
	}
}

func TestPatchBend(t *testing.T) {
	b := Brush{Radius: 1, MinScale: 1, MaxScale: 1, Seed: 7, Count: 4}
	v := gfx.Instance{}
	v.Transform[0], v.Transform[5], v.Transform[10], v.Transform[15] = 1, 1, 1, 1
	patch, err := b.Scatter(v, func(x, z float32) (float32, bool) { return 2, true })
	if err != nil || len(patch) != 4 {
		t.Fatal(err)
	}
	var p gfx.FramePacket
	AppendGrass(&p, patch, []uv{{patch[0].Transform[12], patch[0].Transform[14]}}, .2)
	if p.Instances[0].Transform[5] > .21 || patch[0].Transform[5] != 1 || p.Instances[0].Transform[13] != 2 {
		t.Fatal("bad blade transform")
	}
}

func TestSquareTextureOddSizes(t *testing.T) {
	const width = 617
	tex, err := SquareTexture("panel", width, make([]byte, 4*width*width), true)
	if err != nil {
		t.Fatal(err)
	}
	if len(tex.Mips) != int(gfx.MipCount(width, width)) {
		t.Fatal("incomplete mip chain")
	}
	for i, m := range tex.Mips {
		if uint64(len(m)) != gfx.LevelBytes(tex.Format, width, width, uint32(i)) {
			t.Fatalf("bad level %d", i)
		}
	}
	last := make([]byte, 3*3*4)
	last[len(last)-1] = 225
	small, err := SquareTexture("edge", 3, last, false)
	if err != nil || small.Mips[1][3] != 25 {
		t.Fatal("dropped trailing texel", err)
	}
	if _, err = SquareTexture("invalid", 2, last, true); err == nil {
		t.Fatal("accepted malformed texture")
	}
}
