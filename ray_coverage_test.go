package render

import (
	"encoding/binary"
	"testing"

	"github.com/trogonengine/core/contracts/gfx"
)

func TestCoverageStorageLimit(t *testing.T) {
	part := &rtPart{uv: make([]byte, 24)}
	a, b := coverageKey{part, 1, .5}, coverageKey{part, 1, -1}
	c := rayCoverage{keys: []coverageKey{{}, a, b, a}, active: map[coverageKey]uint32{a: 0, b: 0}}
	textures := map[gfx.TextureID]rayAlpha{1: {2, 2, []byte{42, 0, 127, 255}}}
	const size = 4 + 24 + 4 + 2*20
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
