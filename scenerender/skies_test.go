package scenerender

import (
	"bytes"
	"image"
	"log/slog"
	"testing"
	"uuid"

	"github.com/go-gl/mathgl/mgl32"

	"github.com/trogonengine/core"
	"github.com/trogonengine/core/contracts/assets"
	"github.com/trogonengine/core/contracts/gfx"
	"github.com/trogonengine/core/contracts/world"
)

// skyTexture is a registry with one texture, ready after a while.
type skyTexture struct {
	emptyRegistry
	data  assets.Texture
	ready bool
	rev   uint32
}

func (r *skyTexture) Status(assets.Handle) assets.Status {
	if !r.ready {
		return assets.Status{State: assets.StatePending}
	}
	return assets.Status{State: assets.StateReady, Revision: r.rev}
}
func (r *skyTexture) Texture(assets.Handle) (*assets.Texture, bool) { t := r.data; return &t, r.ready }

// moved is a world that a tick has moved.
type moved struct {
	*entities
	was map[world.Entity]world.GlobalTransform
}

func (m moved) Previous(e world.Entity) (world.GlobalTransform, bool) {
	g, ok := m.was[e]
	return g, ok
}

type decoder struct{ gfx.Renderer }

func (decoder) DecodeTexture(d *gfx.TextureData) ([]byte, error) {
	return bytes.Repeat([]byte{77}, int(4*d.Width*d.Height)), nil
}

// The components of the sky reach the packet, and move by the time of the
// simulation alone.
func TestSkyComponents(t *testing.T) {
	p := New(Config{Width: 64, Height: 36, Log: slog.New(slog.DiscardHandler)})
	reg := &skyTexture{rev: 1, data: assets.Texture{Width: 2, Height: 1, Format: assets.TexRGBA8, Mips: [][]byte{{200, 0, 90, 255, 0, 0, 0, 0}}}}
	p.reg, p.log, p.viewRect, p.alpha = reg, p.cfg.Log, image.Rect(0, 0, 64, 36), 1
	s := &entities{types: world.NewTypes()}
	for _, c := range append(skyComponents(), world.Define[world.GlobalTransform](world.GlobalTransform{})) {
		if err := s.types.Add(c); err != nil {
			t.Fatal(err)
		}
	}
	draw := func(st world.Store) *gfx.FramePacket {
		out := &gfx.FramePacket{}
		p.pending = 0
		p.drawSkies(nil, st, out)
		return out
	}
	if out := draw(s); out.Environment != (gfx.Environment{}) || len(out.FogVolumes) != 0 || p.skies.moving {
		t.Fatalf("a plain world has %+v", out.Environment)
	}

	fog, air, aurora, optics, clouds := gfx.DefaultSceneFogVolume(), gfx.DefaultSceneAir(), gfx.DefaultSceneAurora(), gfx.DefaultSceneSkyOptics(), gfx.DefaultSceneClouds()
	fog.Size, fog.Wind = mgl32.Vec3{2, 4, 6}, mgl32.Vec3{1, 0, 2}
	clouds.Map, clouds.Wind, clouds.Churn = uuid.UUID{15: 7}, mgl32.Vec3{10, 5, -4}, 2
	optics.Rain = .5
	s.at(mgl32.Vec3{1, 2, 3}, gfx.SceneFogVolumeComponentID, &fog)
	s.at(mgl32.Vec3{0, -7, 0}, gfx.SceneAirComponentID, &air)
	north := s.at(mgl32.Vec3{}, gfx.SceneAuroraComponentID, &aurora)
	north[world.GlobalTransformComponentID].(*world.GlobalTransform).Rotation = mgl32.QuatRotate(mgl32.DegToRad(-90), mgl32.Vec3{0, 1, 0})
	s.at(mgl32.Vec3{}, gfx.SceneSkyOpticsComponentID, &optics)
	s.at(mgl32.Vec3{100, 900, 50}, gfx.SceneCloudsComponentID, &clouds)

	if out := draw(s); out.Environment.CloudCover.Map != nil || p.pending != 1 {
		t.Error("a map that still loads must be waited for")
	}
	reg.ready = true
	if !p.skiesChanged() {
		t.Error("a map that arrives changes nothing")
	}
	out := draw(s)
	env := &out.Environment
	if len(out.FogVolumes) != 1 || out.FogVolumes[0].Transform != mgl32.Translate3D(1, 2, 3).Mul4(mgl32.Scale3D(2, 4, 6)) || out.FogVolumes[0].Offset != (mgl32.Vec3{}) {
		t.Errorf("fog volumes %+v", out.FogVolumes)
	}
	if env.Air.Density != 1 || env.Air.SeaLevel != -7 || env.Daylight.SunRadius != air.SunRadius {
		t.Errorf("air %+v", env.Air)
	}
	if env.Aurora.Strength != 1 || env.Aurora.Pole.Sub(mgl32.Vec2{1, 0}).Len() > 1e-5 || env.Optics.Rain != .5 || env.Optics.Halo != 1 {
		t.Errorf("aurora %+v, optics %+v", env.Aurora, env.Optics)
	}
	c := env.CloudCover
	if c.Map == nil || c.Base != 900 || c.Center != (mgl32.Vec2{100, 50}) || c.Size != (mgl32.Vec2{32000, 16000}) || c.Offset != (mgl32.Vec2{}) || c.At(100-8000, 50).Rain < .99 {
		t.Errorf("clouds %+v", c)
	}
	if p.skiesChanged() || p.pending != 0 {
		t.Error("nothing changed")
	}

	// In play they follow the time, and entities their last two poses.
	p.play, p.alpha, p.skies.seconds = true, .5, 10
	was := map[world.Entity]world.GlobalTransform{}
	s.Each([]core.ComponentID{world.GlobalTransformComponentID}, func(e world.Entity) bool {
		was[e] = *s.Get(e, world.GlobalTransformComponentID).(*world.GlobalTransform)
		return true
	})
	first := world.MakeEntity(0, 1)
	g := was[first]
	g.Position[0] = 3
	was[first] = g
	out = draw(moved{s, was})
	if v := out.FogVolumes[0]; v.Offset != (mgl32.Vec3{10, 0, 20}) || v.Transform[12] != 2 {
		t.Errorf("after ten seconds the fog is at %v, blown by %v", v.Transform[12], v.Offset)
	}
	if c := out.Environment.CloudCover; c.Offset != (mgl32.Vec2{100, -40}) || c.Churn != 20 || out.Environment.Aurora.Time != 10 || !p.skies.moving {
		t.Errorf("after ten seconds clouds %+v, aurora %+v", c, out.Environment.Aurora)
	}
	var played world.Store = moved{s, was}
	if allocs := testing.AllocsPerRun(20, func() {
		out.Reset()
		p.drawSkies(nil, played, out)
	}); allocs > 0 {
		t.Errorf("a frame allocates %v times", allocs)
	}

	// A new version of the picture replaces it. One that cannot be read
	// leaves the old one.
	old := out.Environment.CloudCover.Map
	reg.rev, reg.data.Format = 2, assets.TextureFormat(250)
	if !p.skiesChanged() {
		t.Error("a reload changes nothing")
	}
	if m := draw(moved{s, was}).Environment.CloudCover.Map; m != old || old == nil {
		t.Error("a broken picture replaces a good one")
	}
	reg.rev, reg.data.Format = 3, assets.TexRGBA8SRGB
	if m := draw(moved{s, was}).Environment.CloudCover.Map; m == old || m == nil {
		t.Error("the new picture is not used")
	}
	// The renderer decodes a compressed one.
	p.r = decoder{}
	reg.rev, reg.data.Format, reg.data.Width = 4, assets.TexBC7, 4
	if m := draw(moved{s, was}).Environment.CloudCover.Map; m == nil || m.Width != 4 || m.Texels[0] != 77 {
		t.Errorf("a compressed picture gives %+v", m)
	}
	clouds.Thickness = -1
	aurora.Strength = -1
	air.Haze = -1
	if out := draw(moved{s, was}); out.Environment.CloudCover.Map != nil || out.Environment.Aurora != (gfx.Aurora{}) || out.Environment.Air != (gfx.Air{}) {
		t.Error("broken settings reach the renderer")
	}
}
