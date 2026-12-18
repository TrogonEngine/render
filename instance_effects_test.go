package render

import (
	"encoding/binary"
	"math"
	"testing"

	"github.com/trogonengine/core/contracts/gfx"
	"github.com/trogonengine/render/null"
)

// The two effects once occupied the same four bytes in different trees.
// Exercise consecutive partial uploads with both effects active, then
// remove each in turn to catch stale data in the reused record.
func TestMorphAndFade(t *testing.T) {
	r, dev := newRenderer(t, null.Config{}, Config{})
	defer closeAll(t, r, dev)
	id, err := r.CreateMesh(many(2))
	if err != nil {
		t.Fatal(err)
	}
	if err := r.PrewarmBuiltins(); err != nil {
		t.Fatal(err)
	}
	p := packet([]gfx.MeshID{id}, 1)
	p.Morphs = []gfx.MorphWeight{{Target: 0, Weight: .25}}
	for _, tc := range []struct {
		fade  float32
		count uint32
	}{{.25, 1}, {-.75, 1}, {-.75, 0}, {0, 1}, {0, 0}} {
		p.Frame++
		p.Instances[0].Fade = tc.fade
		p.Instances[0].Morphs = gfx.MorphRange{Count: tc.count}
		if err := r.Render(p); err != nil {
			t.Fatal(err)
		}
		if len(r.batches) != 1 || r.batches[0].fading != (tc.fade != 0) || r.batches[0].morphed != (tc.count != 0) {
			t.Fatalf("batch for %+v: %+v", tc, r.batches)
		}
		fade := math.Float32frombits(binary.LittleEndian.Uint32(r.instData[92:]))
		count := binary.LittleEndian.Uint32(r.instData[96:]) & 31
		if fade != tc.fade || count != tc.count {
			t.Fatalf("packed fade %v, count %d, want %+v", fade, count, tc)
		}
	}
}
