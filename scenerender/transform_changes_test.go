package scenerender

import (
	"math"
	"slices"
	"testing"
	"uuid"

	"github.com/trogonengine/core"
	"github.com/trogonengine/core/contracts/gfx"
	"github.com/trogonengine/core/contracts/world"
	worldplugin "github.com/trogonengine/core/world"
)

type countedStore struct {
	*worldplugin.Store
	meshScans int
}

func (s *countedStore) Each(with []core.ComponentID, fn func(world.Entity) bool) {
	if slices.Contains(with, gfx.MeshInstanceComponentID) {
		s.meshScans++
	}
	s.Store.Each(with, fn)
}

type deltaScene struct {
	*snapshotScene
	store    *countedStore
	renderer *trackedRenderer
	packets  gfx.Packets
}

func makeDeltaScene(t testing.TB, n int) *deltaScene {
	x := makeSnapshotScene(t, 0)
	types := x.s.types
	if err := types.Add(world.Define[world.Transform](world.IdentityTransform())); err != nil {
		t.Fatal(err)
	}
	s := &countedStore{Store: worldplugin.NewStore(types)}
	for i := range n {
		e, err := s.Spawn(world.DeriveID(7, uint64(i)))
		if err != nil {
			t.Fatal(err)
		}
		tr, err := s.Add(e, world.TransformComponentID)
		if err != nil {
			t.Fatal(err)
		}
		tr.(*world.Transform).Position[0] = float32(i)
		mi, err := s.Add(e, gfx.MeshInstanceComponentID)
		if err != nil {
			t.Fatal(err)
		}
		mi.(*gfx.MeshInstance).Mesh = uuid.UUID{15: 1}
	}
	s.Propagate()
	x.p.changes.checkOrder([]string{SystemExtract, "render.publish"})
	return &deltaScene{snapshotScene: x, store: s, renderer: &trackedRenderer{snapshotRenderer: x.r}}
}

func (x *deltaScene) step() *gfx.FramePacket {
	p, pk, s := x.p, &x.packets, x.store
	p.publishing++
	dst := pk.Back()
	tracker := p.beginTracking(pk, x.renderer)
	before := p.snapshot.reused
	p.viewport(nil, x.renderer, s, dst, x.w, s.Changes())
	p.finishTracking(pk, tracker, 0, before != p.snapshot.reused, false)
	p.last = lastFrame{w: x.w, epoch: x.w.Epoch(), changes: s.Changes(), viewRect: p.viewRect, play: p.play, moving: p.moving, alpha: p.alpha}
	pk.Publish()
	p.sweep(p.publishing)
	return dst
}

func TestTransformSnapshotSubmeshes(t *testing.T) {
	x := makeDeltaScene(t, 8)
	s := x.store
	first := x.step()
	if len(first.Instances) != 16 {
		t.Fatalf("got %d instances", len(first.Instances))
	}
	a, _ := s.Lookup(first.Instances[4].Entity)
	b, _ := s.Lookup(first.Instances[12].Entity)
	tr := world.Write[world.Transform](nil, s)
	tr.Get(b).Position[0] = 100
	tr.Get(a).Position[0] = 200
	s.Propagate()
	tr.Get(b).Position[0] = 300
	s.Propagate()
	next := x.step()
	if s.meshScans != 1 || !slices.Equal(x.renderer.edits, []int{4, 5, 12, 13}) {
		t.Fatalf("mesh scans=%d edited=%v", s.meshScans, x.renderer.edits)
	}
	for i, old := range first.Instances {
		want := old
		switch i {
		case 4, 5:
			want.Transform[12] = 200
		case 12, 13:
			want.Transform[12] = 300
		}
		if next.Instances[i] != want {
			t.Fatalf("slot %d changed unexpectedly", i)
		}
	}
	x.step()
	if len(x.renderer.edits) != 0 || s.meshScans != 1 {
		t.Fatal("edit carried over into settled frame")
	}
	tr.Get(a).Position[1] = float32(math.NaN())
	s.Propagate()
	if len(x.step().Instances) != 14 || s.meshScans != 2 {
		t.Fatal("kept rejected mesh")
	}
	tr.Get(a).Position[1] = 0
	s.Propagate()
	if len(x.step().Instances) != 16 || s.meshScans != 3 {
		t.Fatal("missed newly drawable mesh")
	}
	s.Touch()
	x.step()
	if s.meshScans != 4 {
		t.Fatal("trusted unknown edit")
	}
	if err := s.Destroy(a); err != nil {
		t.Fatal(err)
	}
	if len(x.step().Instances) != 14 || s.meshScans != 5 {
		t.Fatal("trusted obsolete topology")
	}
}

func TestTransformSnapshotInterpolation(t *testing.T) {
	x := makeDeltaScene(t, 4)
	s := x.store
	x.p.play = true
	e, _ := s.Lookup(world.DeriveID(7, 0))
	if _, err := s.Add(e, gfx.CameraComponentID); err != nil {
		t.Fatal(err)
	}
	if _, err := s.Add(e, gfx.SceneLightComponentID); err != nil {
		t.Fatal(err)
	}
	s.Propagate()
	x.step()
	world.Write[world.Transform](nil, s).Get(e).Position[0] = 8
	s.Propagate()
	check := func(alpha, want float32, moving bool) {
		t.Helper()
		x.p.alpha = alpha
		f := x.step()
		if len(f.Views) != 1 || f.Views[0].View[12] != -want || len(f.Lights) != 1 || f.Lights[0].Position[0] != want {
			t.Fatalf("nonmesh contributions stale at %g", alpha)
		}
		if len(x.renderer.edits) != 2 || f.Instances[x.renderer.edits[0]].Transform[12] != want || x.p.moving != moving || s.meshScans != 1 {
			t.Fatalf("alpha=%g moving=%t edits=%v scans=%d", alpha, x.p.moving, x.renderer.edits, s.meshScans)
		}
	}
	check(.25, 2, true)
	check(.5, 4, true)
	s.Propagate() // same current pose, previous pose catches up
	check(.5, 8, false)
}

func BenchmarkSparseTransformExtraction(b *testing.B) {
	for _, mode := range []string{"traverse", "patch"} {
		b.Run(mode, func(b *testing.B) {
			x := makeDeltaScene(b, 10000)
			x.r.enabled = mode == "patch"
			s := x.store
			e, _ := s.Lookup(world.DeriveID(7, 5000))
			x.step()
			x.step()
			baseline := s.meshScans
			b.ReportAllocs()
			for b.Loop() {
				world.Write[world.Transform](nil, s).Get(e).Position[0]++
				s.Propagate()
				x.step()
			}
			b.ReportMetric(float64(s.meshScans-baseline)/float64(b.N), "mesh-scans/op")
		})
	}
}
