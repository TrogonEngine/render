package scenerender

import (
	"encoding/binary"
	"math"
	"slices"
	"testing"
	"uuid"

	"github.com/trogonengine/core"
	"github.com/trogonengine/core/contracts/gfx"
	"github.com/trogonengine/core/contracts/world"
)

type countedStore struct {
	*snapshotStore
	changes, gap uint64
	entries      [16]uuid.UUID
	meshScans    int
}

func (s *countedStore) Each(with []core.ComponentID, fn func(world.Entity) bool) {
	if slices.Contains(with, gfx.MeshInstanceComponentID) {
		s.meshScans++
	}
	s.entities.Each(with, fn)
}

// Model the optional journal through the store contract. The Core tests
// cover propagation, ring overflow and structural changes in the real store.
func (s *countedStore) ID(e world.Entity) (id uuid.UUID) {
	binary.BigEndian.PutUint32(id[12:], e.Index()+1)
	return
}
func (s *countedStore) Lookup(id uuid.UUID) (world.Entity, bool) {
	i := binary.BigEndian.Uint32(id[12:]) - 1
	return world.MakeEntity(i, 1), int(i) < len(s.all)
}
func (s *countedStore) Changes() uint64 { return s.changes }
func (s *countedStore) Touch()          { s.changes++; s.gap = s.changes }
func (s *countedStore) TouchTransform() { s.Touch() }
func (s *countedStore) ChangedTransforms(since uint64, dst []uuid.UUID) ([]uuid.UUID, bool) {
	if since < s.gap || s.changes-since > uint64(len(s.entries)) {
		return dst, false
	}
	for ; since < s.changes; since++ {
		dst = append(dst, s.entries[since%uint64(len(s.entries))])
	}
	return dst, true
}
func (s *countedStore) Previous(e world.Entity) (world.GlobalTransform, bool) {
	if e.Index() == 0 {
		return s.previous, s.placed
	}
	return *s.pose(e), s.placed
}
func (s *countedStore) pose(e world.Entity) *world.GlobalTransform {
	return s.Get(e, world.GlobalTransformComponentID).(*world.GlobalTransform)
}
func (s *countedStore) move(e world.Entity, axis int, pos float32) {
	g := s.pose(e)
	s.previous = *g
	g.Position[axis] = pos
	s.entries[s.changes%uint64(len(s.entries))] = s.ID(e)
	s.changes++
}

type deltaScene struct {
	*snapshotScene
	store    *countedStore
	renderer *trackedRenderer
	packets  gfx.Packets
}

func makeDeltaScene(t testing.TB, n int) *deltaScene {
	x := makeSnapshotScene(t, n)
	s := &countedStore{snapshotStore: x.s}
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
	s.move(b, 0, 100)
	s.move(a, 0, 200)
	s.move(b, 0, 300)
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
	s.move(a, 1, float32(math.NaN()))
	if len(x.step().Instances) != 14 || s.meshScans != 2 {
		t.Fatal("kept rejected mesh")
	}
	s.move(a, 1, 0)
	if len(x.step().Instances) != 16 || s.meshScans != 3 {
		t.Fatal("missed newly drawable mesh")
	}
	s.Touch()
	x.step()
	if s.meshScans != 4 {
		t.Fatal("trusted unknown edit")
	}
	delete(s.all[a.Index()], gfx.MeshInstanceComponentID)
	s.Touch()
	if len(x.step().Instances) != 14 || s.meshScans != 5 {
		t.Fatal("trusted obsolete topology")
	}
}

func TestTransformSnapshotInterpolation(t *testing.T) {
	x := makeDeltaScene(t, 4)
	s := x.store
	x.p.play = true
	e := world.MakeEntity(0, 1)
	cam, light := gfx.DefaultCamera(), gfx.DefaultSceneLight()
	s.all[0][gfx.CameraComponentID] = &cam
	s.all[0][gfx.SceneLightComponentID] = &light
	s.placed = true
	s.previous = *s.pose(e)
	x.step()
	s.move(e, 0, 8)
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
	s.previous = *s.pose(e) // same current pose, previous pose catches up
	check(.5, 8, false)
}

func BenchmarkSparseTransformExtraction(b *testing.B) {
	for _, mode := range []string{"traverse", "patch"} {
		b.Run(mode, func(b *testing.B) {
			x := makeDeltaScene(b, 10000)
			x.r.enabled = mode == "patch"
			s := x.store
			e := world.MakeEntity(5000, 1)
			x.step()
			x.step()
			baseline := s.meshScans
			b.ReportAllocs()
			for b.Loop() {
				s.move(e, 0, s.pose(e).Position[0]+1)
				x.step()
			}
			b.ReportMetric(float64(s.meshScans-baseline)/float64(b.N), "mesh-scans/op")
		})
	}
}

func TestRotatingPacketEdits(t *testing.T) {
	x := makeDeltaScene(t, 2048)
	x.step()
	x.step()
	x.step()
	for k := range 20 {
		e := world.MakeEntity(uint32(7*k+1), 1)
		x.store.move(e, 0, float32(-1-k))
		prev, _ := x.packets.Front()
		before := slices.Clone(prev.Instances)
		next := x.step()
		if x.p.CopiedInstances() > 4 || !slices.Equal(prev.Instances[:len(before)], before) || !slices.Equal(next.Instances, x.p.snapshot.packet.Instances) || !slices.Equal(next.Morphs, x.p.snapshot.packet.Morphs) {
			t.Fatalf("publication %d incomplete or aliased, copied %d", k, x.p.CopiedInstances())
		}
	}
	x.step()
	x.step()
	if x.p.CopiedInstances() != 0 {
		t.Fatal("copied settled records")
	}
	x.packets.Back().Instances = make([]gfx.Instance, 0, 8192)
	if !slices.Equal(x.step().Instances, x.p.snapshot.packet.Instances) || x.p.CopiedInstances() != 4096 {
		t.Fatal("trusted new buffer")
	}
	// Discarded writes can leave the old capacity intact.
	if x.packets.Extract(core.FrameTime{Frame: 40}) {
		t.Fatal("idle extraction")
	}
	x.packets.Back().Instances = append(x.packets.Back().Instances, gfx.Instance{})
	x.packets.Publish()
	if !slices.Equal(x.step().Instances, x.p.snapshot.packet.Instances) {
		t.Fatal("kept skipped writes")
	}
}

func TestRotatingPacketStructuralEdits(t *testing.T) {
	x := makeDeltaScene(t, 512)
	cam := gfx.DefaultCamera()
	x.store.all[1][gfx.CameraComponentID] = &cam
	check := func(copies int) {
		t.Helper()
		p := x.step()
		f := &x.p.snapshot.packet
		if !slices.Equal(p.Instances, f.Instances) || !slices.Equal(p.Views, f.Views) || !slices.Equal(p.Morphs, f.Morphs) || x.p.CopiedInstances() != copies {
			t.Fatalf("stale data or wrong copy count at publication %d, got %d want %d", x.p.publishing, x.p.CopiedInstances(), copies)
		}
	}
	x.step()
	x.step()
	check(0)
	// No usable journal, but only one entity really changed. A full
	// extraction should still prime the returning packet with these edits.
	e := world.MakeEntity(1, 1)
	x.store.pose(e).Position[0] = 10
	x.store.Touch()
	check(0)
	x.store.move(e, 0, 11)
	check(2)
	x.store.move(e, 0, 12)
	check(2)
	if x.packets.Back().Views[:1][0].View[12] != -11 {
		t.Fatal("mutated other slot")
	}
	// Truncating and re-extending within capacity must not resurrect
	// the stale tail or overwrite unchanged records.
	last := x.store.all[len(x.store.all)-1]
	mesh := last[gfx.MeshInstanceComponentID]
	delete(last, gfx.MeshInstanceComponentID)
	x.store.Touch()
	check(0)
	check(0)
	last[gfx.MeshInstanceComponentID] = mesh
	x.store.Touch()
	check(0)
	check(2)
	check(0)
}

func TestRotatingPacketPrefix(t *testing.T) {
	x := makeDeltaScene(t, 512)
	for k := 0; k < 8; k++ {
		p, pk, s := x.p, &x.packets, x.store
		s.move(world.MakeEntity(6, 1), 0, float32(k))
		if k == 3 {
			s.Touch()
		}
		p.publishing++
		dst := pk.Back()
		dst.Instances = append(dst.Instances, gfx.Instance{Mesh: gfx.MeshID(k + 1)})
		tracker := p.beginTracking(pk, x.renderer)
		before := p.snapshot.reused
		p.viewport(nil, x.renderer, s, dst, x.w, s.Changes())
		p.finishTracking(pk, tracker, 1, before != p.snapshot.reused, false)
		p.last = lastFrame{w: x.w, epoch: x.w.Epoch(), changes: s.Changes(), viewRect: p.viewRect, play: p.play, alpha: p.alpha}
		pk.Publish()
		p.sweep(p.publishing)
		if k > 0 && (!slices.Equal(x.renderer.edits, []int{0, 13, 14}) || !slices.Equal(dst.Instances[1:], p.snapshot.packet.Instances)) {
			t.Fatal(k, x.renderer.edits)
		}
	}
}
