package render

import (
	"encoding/binary"
	"testing"

	"github.com/trogonengine/core/contracts/gfx"
)

func TestCoverageStorageLimit(t *testing.T) {
	part := &rtPart{uv: make([]byte, 24)}
	a, b := coverageKey{part: part, texture: 1, threshold: .5}, coverageKey{part: part, texture: 1, threshold: -1}
	c := rayCoverage{keys: []coverageKey{{}, a, b, a}, active: map[coverageKey]uint32{a: 0, b: 0}}
	textures := map[gfx.TextureID]rayAlpha{1: {2, 2, []byte{42, 0, 127, 255}}}
	const size = 4 + 24 + 4 + 2*48
	if c.pack(textures, size-1) || cap(c.data) != 0 {
		t.Fatal("allocated oversized coverage")
	}
	if !c.pack(textures, size) || len(c.data) != size {
		t.Fatalf("shared data size %d", len(c.data))
	}
	for _, key := range []coverageKey{a, b} {
		h := c.data[4*c.active[key]:]
		if binary.LittleEndian.Uint32(h[4:]) != 1 || binary.LittleEndian.Uint32(h[8:]) != 7 {
			t.Fatal("missing shared UVs or alpha plane")
		}
	}
}

func TestRayTileBudget(t *testing.T) {
	a := coverageKey{maps: [5]gfx.TextureID{1, 1, 2}}
	b := coverageKey{maps: [5]gfx.TextureID{1, 2, 3}, root: 9}
	c := rayCoverage{keys: []coverageKey{a, a, b}, active: map[coverageKey]uint32{a: 0, b: 0}}
	const end = 256 + 3*rayTileBytes
	if !c.pack(nil, end) {
		t.Fatal("header packing failed")
	}
	c.tiles.prepare(uint64(len(c.data)), 256, end, c.keys, c.active, c.data)
	if c.tiles.end != end || len(c.tiles.jobs) != 3 {
		t.Fatalf("tiles %+v", c.tiles)
	}
	for i, j := range c.tiles.jobs {
		if j.offset != uint64(256+i*rayTileBytes) {
			t.Errorf("tile %d offset %d", i, j.offset)
		}
	}
	offsets := func(k coverageKey) (v [3]uint32) {
		for i := range v {
			v[i] = binary.LittleEndian.Uint32(c.data[4*(int(c.active[k])+7+i):]) * 4
		}
		return
	}
	if offsets(a) != [3]uint32{256, 256, 256 + rayTileBytes} || offsets(b) != [3]uint32{256 + 2*rayTileBytes, 256 + rayTileBytes, 0} {
		t.Fatal("shared, virtual or out-of-budget texture offset", offsets(a), offsets(b))
	}
}
