package scenerender

import (
	"image"
	"log/slog"
	"math"
	"testing"
	"uuid"

	"github.com/go-gl/mathgl/mgl32"

	"github.com/trogonengine/core"
	"github.com/trogonengine/core/contracts/assets"
	"github.com/trogonengine/core/contracts/gfx"
	"github.com/trogonengine/core/contracts/world"
)

// entities is a store that only looks components up.
type entities struct {
	world.Store
	types *world.Types
	all   []map[core.ComponentID]any
}

func (s *entities) Types() *world.Types         { return s.types }
func (s *entities) ID(e world.Entity) uuid.UUID { return uuid.UUID{15: byte(e.Index())} }
func (s *entities) Lookup(id uuid.UUID) (world.Entity, bool) {
	return world.MakeEntity(uint32(id[15]), 1), int(id[15]) < len(s.all)
}
func (s *entities) Get(e world.Entity, c core.ComponentID) any {
	return s.all[e.Index()][c]
}
func (s *entities) Each(with []core.ComponentID, fn func(world.Entity) bool) {
	for i, has := range s.all {
		ok := true
		for _, c := range with {
			ok = ok && has[c] != nil
		}
		if ok && !fn(world.MakeEntity(uint32(i), 1)) {
			return
		}
	}
}

// at adds an entity with one component at pos.
func (s *entities) at(pos mgl32.Vec3, id core.ComponentID, c any) map[core.ComponentID]any {
	e := map[core.ComponentID]any{id: c,
		world.GlobalTransformComponentID: &world.GlobalTransform{Position: pos, Rotation: mgl32.QuatIdent(), Scale: mgl32.Vec3{1, 1, 1}}}
	s.all = append(s.all, e)
	return e
}

// Fog, decals and the camera's lens reach the packet where their entities
// are.
func TestExtractAtmosphere(t *testing.T) {
	p := New(Config{Width: 64, Height: 36, Log: slog.New(slog.DiscardHandler)})
	p.reg, p.log = emptyRegistry{}, p.cfg.Log
	p.viewRect, p.alpha = image.Rect(0, 0, 64, 36), 1
	s := &entities{types: world.NewTypes()}
	for _, c := range []world.ComponentType{world.Define[gfx.MeshInstance](gfx.MeshInstance{}), world.Define[gfx.SceneLight](gfx.DefaultSceneLight()),
		world.Define[gfx.Camera](gfx.DefaultCamera()), world.Define[gfx.Sun](gfx.DefaultSun()), world.Define[gfx.SceneFog](gfx.DefaultSceneFog()),
		world.Define[gfx.SceneDecal](gfx.DefaultSceneDecal()), world.Define[gfx.SceneLens](gfx.DefaultSceneLens()),
		world.Define[gfx.MorphWeights](gfx.DefaultMorphWeights()), world.Define[gfx.SceneImpostor](gfx.DefaultSceneImpostor()), world.Define[gfx.CapsuleShadow](gfx.DefaultCapsuleShadow()), world.Define[gfx.SceneClipPlay](gfx.DefaultSceneClipPlay()), world.Define[gfx.SceneCloth](gfx.DefaultSceneCloth()), world.Define[gfx.SceneClothCollider](gfx.DefaultSceneClothCollider()), world.Define[gfx.SceneTracks](gfx.DefaultSceneTracks()), world.Define[gfx.SceneTrackSource](gfx.DefaultSceneTrackSource()), world.Define[gfx.SceneGrass](gfx.DefaultSceneGrass()), world.Define[gfx.SceneGrassPusher](gfx.DefaultSceneGrassPusher()), world.Define[gfx.SceneHairVolume](gfx.DefaultSceneHairVolume()), world.Define[gfx.ScenePortal](gfx.DefaultScenePortal()), world.Define[gfx.SceneScreen](gfx.DefaultSceneScreen()), world.Define[gfx.SceneVideo](gfx.DefaultSceneVideo()), world.Define[gfx.SceneVolume](gfx.DefaultSceneVolume()),
		world.Define[world.GlobalTransform](world.GlobalTransform{})} {
		if err := s.types.Add(c); err != nil {
			t.Fatal(err)
		}
	}
	draw := func() *gfx.FramePacket {
		out := &gfx.FramePacket{}
		p.draw(nil, nil, s, out)
		return out
	}
	camera := gfx.DefaultCamera()
	cam := s.at(mgl32.Vec3{0, 1, 5}, gfx.CameraComponentID, &camera)
	if out := draw(); out.Fog != (gfx.Fog{}) || len(out.Decals) != 0 || len(out.Views) != 1 || out.Views[0].Lens != (gfx.Lens{}) {
		t.Fatalf("a plain world has fog %+v, %d decals, views %+v", out.Fog, len(out.Decals), out.Views)
	}

	cam[gfx.SceneLensComponentID] = &gfx.SceneLens{AutoExposure: true, Vignette: .3, FStop: 2, FocusDistance: 4}
	nan := float32(math.NaN())
	s.at(mgl32.Vec3{0, nan, 0}, gfx.SceneFogComponentID, &gfx.SceneFog{Density: 9})
	s.at(mgl32.Vec3{7, 1.5, 0}, gfx.SceneFogComponentID, &gfx.SceneFog{Color: mgl32.Vec3{.1, .2, .3}, Density: .05, Falloff: .4, Start: 2, MaxOpacity: .9, Sun: .5})
	s.at(mgl32.Vec3{}, gfx.SceneFogComponentID, &gfx.SceneFog{Density: 9}) // the first one counts
	d := gfx.DefaultSceneDecal()
	d.Size, d.Color, d.MaxAngle, d.Order = mgl32.Vec3{2, 3, 4}, mgl32.Vec4{1, 0, 0, .5}, .7, 3
	s.at(mgl32.Vec3{1, 2, 3}, gfx.SceneDecalComponentID, &d)
	// Neither of these can be drawn.
	broken, lost := d, d
	broken.Size[1] = nan
	s.at(mgl32.Vec3{}, gfx.SceneDecalComponentID, &broken)
	lost.Material = uuid.UUID{6: 0x70, 8: 0x80, 15: 99}
	s.at(mgl32.Vec3{}, gfx.SceneDecalComponentID, &lost)

	out := draw()
	if want := (gfx.Fog{Color: mgl32.Vec3{.1, .2, .3}, Density: .05, Falloff: .4, Height: 1.5, Start: 2, MaxOpacity: .9, Sun: .5}); out.Fog != want {
		t.Errorf("fog %+v, want %+v", out.Fog, want)
	}
	want := gfx.Decal{Transform: mgl32.Translate3D(1, 2, 3).Mul4(mgl32.Scale3D(2, 3, 4)), Color: d.Color, MaxAngle: .7, Order: 3}
	if len(out.Decals) != 1 || out.Decals[0] != want {
		t.Errorf("decals %+v, want %+v", out.Decals, want)
	}
	if want := (gfx.Lens{AutoExposure: true, Vignette: .3, FStop: 2, FocusDistance: 4}); out.Views[0].Lens != want {
		t.Errorf("lens %+v, want %+v", out.Views[0].Lens, want)
	}
}

// With several cameras in a world, the configuration says which one draws.
func TestWhichCamera(t *testing.T) {
	p := New(Config{Width: 64, Height: 36, Log: slog.New(slog.DiscardHandler)})
	p.reg, p.log = emptyRegistry{}, p.cfg.Log
	p.viewRect, p.alpha = image.Rect(0, 0, 64, 36), 1
	s := &entities{types: world.NewTypes()}
	for _, c := range []world.ComponentType{world.Define[gfx.MeshInstance](gfx.MeshInstance{}), world.Define[gfx.SceneLight](gfx.DefaultSceneLight()),
		world.Define[gfx.Camera](gfx.DefaultCamera()), world.Define[gfx.Sun](gfx.DefaultSun()), world.Define[gfx.SceneFog](gfx.DefaultSceneFog()),
		world.Define[gfx.SceneDecal](gfx.DefaultSceneDecal()), world.Define[gfx.SceneLens](gfx.DefaultSceneLens()),
		world.Define[gfx.MorphWeights](gfx.DefaultMorphWeights()), world.Define[gfx.SceneImpostor](gfx.DefaultSceneImpostor()), world.Define[gfx.CapsuleShadow](gfx.DefaultCapsuleShadow()), world.Define[gfx.SceneClipPlay](gfx.DefaultSceneClipPlay()), world.Define[gfx.SceneCloth](gfx.DefaultSceneCloth()), world.Define[gfx.SceneClothCollider](gfx.DefaultSceneClothCollider()), world.Define[gfx.SceneTracks](gfx.DefaultSceneTracks()), world.Define[gfx.SceneTrackSource](gfx.DefaultSceneTrackSource()), world.Define[gfx.SceneGrass](gfx.DefaultSceneGrass()), world.Define[gfx.SceneGrassPusher](gfx.DefaultSceneGrassPusher()), world.Define[gfx.SceneHairVolume](gfx.DefaultSceneHairVolume()), world.Define[gfx.ScenePortal](gfx.DefaultScenePortal()), world.Define[gfx.SceneScreen](gfx.DefaultSceneScreen()), world.Define[gfx.SceneVideo](gfx.DefaultSceneVideo()), world.Define[gfx.SceneVolume](gfx.DefaultSceneVolume()), world.Define[world.GlobalTransform](world.GlobalTransform{})} {
		if err := s.types.Add(c); err != nil {
			t.Fatal(err)
		}
	}
	camera := gfx.DefaultCamera()
	s.at(mgl32.Vec3{0, 0, 1}, gfx.CameraComponentID, &camera)
	s.at(mgl32.Vec3{0, 0, 2}, gfx.CameraComponentID, &camera)
	fog := gfx.DefaultSceneFog()
	s.at(mgl32.Vec3{0, 0, 3}, gfx.SceneFogComponentID, &fog)
	for _, c := range []struct {
		name string
		id   uuid.UUID
		z    float32 // of the camera that draws; 0 for none
	}{
		{"none named", uuid.UUID{}, 1},
		{"the second", uuid.UUID{15: 1}, 2},
		{"no camera", uuid.UUID{15: 2}, 0},
		{"no entity", uuid.UUID{15: 9}, 0},
	} {
		p.cfg.Camera = c.id
		out := &gfx.FramePacket{}
		p.draw(nil, nil, s, out)
		switch {
		case c.z == 0:
			if len(out.Views) != 0 {
				t.Errorf("%s: %d views", c.name, len(out.Views))
			}
		case len(out.Views) != 1 || out.Views[0].View[14] != -c.z:
			t.Errorf("%s: views %+v, want the one at %v", c.name, out.Views, c.z)
		}
	}
}

// emptyRegistry never has anything.
type emptyRegistry struct{ assets.Registry }

func (emptyRegistry) NewScope(string) (assets.ScopeID, error) { return 1, nil }
func (emptyRegistry) ReleaseScope(assets.ScopeID) error       { return nil }
func (emptyRegistry) Subscribe(func(assets.Event)) func()     { return func() {} }
func (emptyRegistry) Status(assets.Handle) assets.Status {
	return assets.Status{State: assets.StateFailed}
}
func (emptyRegistry) Request(assets.ScopeID, assets.GUID, assets.Kind) (assets.Handle, error) {
	return 1, nil
}
