package scenerender

import (
	"image"
	"log/slog"
	"testing"
	"uuid"

	"github.com/go-gl/mathgl/mgl32"
	"github.com/trogonengine/core"
	"github.com/trogonengine/core/contracts/gfx"
	"github.com/trogonengine/core/contracts/world"
)

type snapshotRenderer struct {
	uploads
	enabled bool
}

func (r *snapshotRenderer) RedrawOnChange() bool { return r.enabled }

type snapshotStore struct {
	*entities
	traversals int
	placed     bool
	previous   world.GlobalTransform
}

func (s *snapshotStore) Each(with []core.ComponentID, fn func(world.Entity) bool) {
	s.traversals++
	s.entities.Each(with, fn)
}
func (s *snapshotStore) Previous(world.Entity) (world.GlobalTransform, bool) {
	return s.previous, s.placed
}

type snapshotScene struct {
	p       *Plugin
	r       *snapshotRenderer
	w       *core.World
	s       *snapshotStore
	reg     *meshes
	changes uint64
}

func makeSnapshotScene(t testing.TB, n int) *snapshotScene {
	reg, _, entities := morphScene(t, face(t, []string{"smile"}, []float32{.25}))
	s := &snapshotStore{entities: entities}
	mi := gfx.DefaultMeshInstance()
	mi.Mesh = uuid.UUID{15: 1}
	for i := range n {
		s.at(mgl32.Vec3{float32(i), 0, -2}, gfx.MeshInstanceComponentID, &mi)
	}
	p := New(Config{})
	p.viewRect = image.Rect(0, 0, 128, 64)
	p.reg, p.log, p.alpha = reg, slog.New(slog.DiscardHandler), 1
	return &snapshotScene{p: p, r: &snapshotRenderer{enabled: true}, w: &core.World{}, s: s, reg: reg}
}

func (x *snapshotScene) append(dst *gfx.FramePacket) {
	p := x.p
	p.publishing++
	p.viewport(nil, x.r, x.s, dst, x.w, x.changes)
	p.last = lastFrame{w: x.w, epoch: x.w.Epoch(), changes: x.changes, viewRect: p.viewRect, play: p.play, moving: p.moving, alpha: p.alpha, pending: p.pending}
	p.sweep(p.publishing)
}

func TestViewportVolumetricFog(t *testing.T) {
	x := makeSnapshotScene(t, 0)
	fog := gfx.SceneFog{
		Color: mgl32.Vec3{.2, .3, .4}, Density: .005, Falloff: .12, Start: 2, Sun: .035,
		Volumetric: true, SunShafts: mgl32.Vec3{1.55, 1.4, 1.3}, SunShaftDistance: 24,
		Distance: 95, Steps: 36, Anisotropy: .18,
	}
	x.s.at(mgl32.Vec3{7, 1.5, 0}, gfx.SceneFogComponentID, &fog)
	want := gfx.VolumetricFog{
		Color: fog.Color, Density: fog.Density, Falloff: fog.Falloff, BaseHeight: 1.5,
		Start: fog.Start, Sun: fog.Sun, SunShafts: fog.SunShafts, SunShaftDistance: 24,
		Distance: 95, Steps: 36, Anisotropy: .18,
	}
	for i := range 4 {
		if i == 2 {
			fog.Volumetric = false
			x.changes++
		}
		var dst gfx.FramePacket
		dst.Fog.Density = 1
		dst.Environment.Exposure = float32(i + 1)
		dst.Environment.Fog.Density = float32(i + 2)
		x.append(&dst)
		if dst.Environment.Exposure != float32(i+1) {
			t.Fatal("scene fog overwrote the frame's exposure")
		}
		if fog.Volumetric {
			if dst.Fog != (gfx.Fog{}) || dst.Environment.Fog != want {
				t.Fatalf("frame %d: height fog %+v, volume %+v", i, dst.Fog, dst.Environment.Fog)
			}
		} else if dst.Fog.Density != fog.Density || dst.Environment.Fog.Density != float32(i+2) {
			t.Fatal("basic fog must leave an independently supplied volume alone")
		}
	}
	if x.p.ReusedExtractions() != 2 {
		t.Fatal("expected one cached frame in each mode")
	}
}

func TestViewportSnapshotAppend(t *testing.T) {
	x := makeSnapshotScene(t, 2)
	cam, sun, light, decal := gfx.DefaultCamera(), gfx.DefaultSun(), gfx.DefaultSceneLight(), gfx.DefaultSceneDecal()
	x.s.at(mgl32.Vec3{}, gfx.CameraComponentID, &cam)
	x.s.at(mgl32.Vec3{}, gfx.SunComponentID, &sun)
	x.s.at(mgl32.Vec3{}, gfx.SceneLightComponentID, &light)
	x.s.at(mgl32.Vec3{}, gfx.SceneDecalComponentID, &decal)
	var dst gfx.FramePacket
	dst.AddMorphs([]float32{1})
	x.append(&dst)
	calls := x.s.traversals
	expectedSun := dst.Sun
	dst.Instances[0].Mesh = 999
	dst.Morphs[1].Weight = 1
	dst.Views[0].Width = 1
	for i := range 8 {
		dst.Reset()
		dst.Views = append(dst.Views, gfx.View{Width: 2})
		dst.Instances = append(dst.Instances, gfx.Instance{Mesh: 8})
		dst.Lights = append(dst.Lights, gfx.Light{Range: 3})
		dst.Decals = append(dst.Decals, gfx.Decal{Order: 22})
		dst.Fog.Density = 2
		dst.Sun.Ambient = 42
		for range i {
			dst.AddMorphs([]float32{1})
		}
		x.append(&dst)
		if x.s.traversals != calls || x.p.ReusedExtractions() != uint64(i+1) {
			t.Fatal("clean world traversed again")
		}
		if len(dst.Instances) != 5 || dst.Instances[0].Mesh != 8 || dst.Instances[1].Mesh != 7 || len(dst.Views) != 2 || dst.Views[0].Width != 2 || dst.Views[1].Width != 128 {
			t.Fatal("view or mesh append changed")
		}
		if len(dst.Morphs) != i+2 || dst.Morphs[i].Weight != .25 || dst.Instances[1].Morphs.First != uint32(i) || dst.Instances[4].Morphs.First != uint32(i+1) {
			t.Fatal("morph prefix changed", dst.Morphs)
		}
		if len(dst.Lights) != 2 || dst.Lights[0].Range != 3 || len(dst.Decals) != 2 || dst.Decals[0].Order != 22 || dst.Sun != expectedSun || dst.Fog.Density != 2 {
			t.Fatal("lighting contribution changed")
		}
		if len(x.p.meshes) != 1 {
			t.Fatal("reused upload swept")
		}
	}
}

func TestViewportSnapshotInvalidation(t *testing.T) {
	x := makeSnapshotScene(t, 1)
	var dst gfx.FramePacket
	draw := func(hit bool) {
		t.Helper()
		dst.Reset()
		calls := x.s.traversals
		x.append(&dst)
		if (x.s.traversals == calls) != hit {
			t.Fatalf("expected hit %t, traversals %d to %d", hit, calls, x.s.traversals)
		}
	}
	draw(false)
	draw(true)
	x.changes++
	x.s.all[0][world.GlobalTransformComponentID].(*world.GlobalTransform).Position[0] = 4
	draw(false)
	if dst.Instances[0].Transform[12] != 4 {
		t.Fatal("edit missed")
	}
	draw(true)
	x.reg.rev++
	x.reg.mesh = face(t, []string{"smile"}, []float32{.75})
	draw(false)
	if dst.Morphs[0].Weight != .75 {
		t.Fatal("reload missed")
	}
	x.w = &core.World{}
	draw(false)
	x.p.viewRect.Max.X++
	draw(false)
	x.p.publishing++
	draw(false)
	x.r = &snapshotRenderer{enabled: true}
	draw(false)
	draw(true)
	x.p.draw(nil, x.r, x.s, &gfx.FramePacket{})
	draw(false)
	draw(true)
	x.r.enabled = false
	draw(false)
	draw(false)
	if cap(x.p.snapshot.packet.Instances) != 0 {
		t.Fatal("disabled cache held its instance array")
	}
}

func TestViewportSnapshotPreviousPose(t *testing.T) {
	x := makeSnapshotScene(t, 1)
	x.p.play, x.p.alpha = true, .5
	var dst gfx.FramePacket
	x.append(&dst)
	if len(dst.Instances) != 0 || x.p.snapshot.valid {
		t.Fatal("cached unplaced actor")
	}
	x.s.placed = true
	x.s.previous = *x.s.all[0][world.GlobalTransformComponentID].(*world.GlobalTransform)
	x.s.previous.Position[0] = 4
	x.append(&dst)
	if dst.Instances[0].Transform[12] != 2 || x.p.snapshot.valid {
		t.Fatal("cached moving actor")
	}
	x.s.previous.Position[0] = 0
	dst.Reset()
	x.append(&dst)
	if dst.Instances[0].Transform[12] != 0 || !x.p.snapshot.valid {
		t.Fatal("missed the end of the blend")
	}
	dst.Reset()
	x.append(&dst)
	if x.p.ReusedExtractions() != 1 {
		t.Fatal("settled pose not reused")
	}
}

func BenchmarkViewportExtraction(b *testing.B) {
	for _, mode := range []string{"traverse", "reuse"} {
		b.Run(mode, func(b *testing.B) {
			x := makeSnapshotScene(b, 10000)
			x.r.enabled = mode == "reuse"
			var dst gfx.FramePacket
			x.append(&dst)
			b.ReportAllocs()
			for b.Loop() {
				dst.Reset()
				x.append(&dst)
			}
		})
	}
}
