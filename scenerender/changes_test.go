package scenerender

import (
	"slices"
	"testing"

	"github.com/trogonengine/core/contracts/gfx"
	"github.com/trogonengine/core/contracts/world"
)

type trackedRenderer struct {
	*snapshotRenderer
	edits []int
	calls int
}

func (r *trackedRenderer) TrackInstanceChanges(_ *gfx.Packets, edits []int) {
	r.calls++
	r.edits = append(r.edits[:0], edits...)
}

func TestTrackedExtraction(t *testing.T) {
	x := makeSnapshotScene(t, 8)
	r := &trackedRenderer{snapshotRenderer: x.r}
	p := x.p
	p.changes.checkOrder([]string{SystemExtract, "render.publish"})
	var pk gfx.Packets
	step := func(prefix bool, want int) {
		t.Helper()
		dst := pk.Back()
		if prefix {
			dst.AddMorphs([]float32{1})
		}
		tracker := p.beginTracking(&pk, r)
		old := p.snapshot.reused
		rebased := p.snapshot.morphBase != uint32(len(dst.Morphs))
		x.append(dst)
		p.finishTracking(&pk, tracker, 0, p.snapshot.reused != old, rebased)
		pk.Publish()
		if len(r.edits) != want || !slices.IsSorted(r.edits) || p.changes.previous != nil {
			t.Fatalf("edits=%v want %d", r.edits, want)
		}
	}
	step(false, 0)
	step(false, 0)
	step(true, 16)
	step(false, 16)
	step(false, 0)
	x.changes++
	x.s.all[2][world.GlobalTransformComponentID].(*world.GlobalTransform).Position[0]++
	step(false, 2)
	if !slices.Equal(r.edits, []int{4, 5}) {
		t.Fatalf("unexpected edited slots %v", r.edits)
	}
	p.changes.checkOrder([]string{SystemExtract, "custom.extract", "render.publish"})
	if p.beginTracking(&pk, r) != nil {
		t.Fatal("trusted a non-final writer")
	}
}
