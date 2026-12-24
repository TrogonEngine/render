package scenerender

import (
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

type blobs struct {
	skyTexture
	data []byte
}

func (r *blobs) Get(assets.Handle) (assets.Asset, bool) { return &assets.Blob{Data: r.data}, r.ready }

type tableKeeper struct {
	gfx.Renderer
	sets map[string]*gfx.ColorTable
}

func (k *tableKeeper) SetColorTable(name string, t *gfx.ColorTable) error {
	k.sets[name] = t
	return nil
}

// Volumes of looks and hot air reach the packet, with the colour table that
// the renderer has been given.
func TestLookComponents(t *testing.T) {
	table := &gfx.ColorTable{Size: 2, Cube: make([]mgl32.Vec3, 8), Max: mgl32.Vec3{1, 1, 1}, Title: "dusk"}
	data, err := gfx.EncodeColorTable(table)
	if err != nil {
		t.Fatal(err)
	}
	p := New(Config{Width: 64, Height: 36, Log: slog.New(slog.DiscardHandler)})
	reg, keeper := &blobs{skyTexture{rev: 1}, data}, &tableKeeper{sets: map[string]*gfx.ColorTable{}}
	p.reg, p.r, p.log, p.viewRect, p.alpha = reg, keeper, p.cfg.Log, image.Rect(0, 0, 64, 36), 1
	s := &entities{types: world.NewTypes()}
	for _, c := range append(skyComponents(), world.Define[world.GlobalTransform](world.GlobalTransform{})) {
		if err := s.types.Add(c); err != nil {
			t.Fatal(err)
		}
	}
	draw := func(s world.Store) *gfx.FramePacket {
		out := &gfx.FramePacket{}
		p.pending = 0
		p.drawSkies(nil, s, out)
		return out
	}
	box, all, heat := gfx.DefaultScenePostVolume(), gfx.DefaultScenePostVolume(), gfx.DefaultSceneHeatHaze()
	box.Size, box.Priority, box.Flare, box.Table = mgl32.Vec3{2, 4, 6}, 3, 1.5, uuid.UUID{15: 9}
	all.Size, all.Halation = mgl32.Vec3{}, 1
	s.at(mgl32.Vec3{1, 2, 3}, gfx.ScenePostVolumeComponentID, &box)
	s.at(mgl32.Vec3{4, 0, 0}, gfx.ScenePostVolumeComponentID, &all)
	s.at(mgl32.Vec3{0, 5, 0}, gfx.SceneHeatHazeComponentID, &heat)
	if draw(s); p.pending != 1 || len(keeper.sets) != 0 {
		t.Error("a table that still loads must be waited for")
	}
	reg.ready = true
	if !p.skiesChanged() {
		t.Error("a table that arrives changes nothing")
	}
	out := draw(s)
	if len(out.PostVolumes) != 2 || len(out.HeatVolumes) != 1 || p.pending != 0 || p.skiesChanged() {
		t.Fatalf("%d looks, %d heat", len(out.PostVolumes), len(out.HeatVolumes))
	}
	v := out.PostVolumes[0]
	name := box.Table.String()
	if v.Center != (mgl32.Vec3{1, 2, 3}) || v.HalfExtents != (mgl32.Vec3{1, 2, 3}) || v.BlendRadius != 3 || v.Priority != 3 || v.Look.Flare.Strength != 1.5 ||
		v.Look.Tables[0] != (gfx.TableMix{Table: gfx.ColorTableOf(name), Weight: 1}) || keeper.sets[name] == nil || keeper.sets[name].Title != "dusk" {
		t.Errorf("%+v", v)
	}
	if v = out.PostVolumes[1]; v.Influence(mgl32.Vec3{1e6, 0, 1e6}) != 1 || v.Look.Halation.Strength != 1 {
		t.Errorf("a volume without a size is not everywhere: %+v", v)
	}
	if h := out.HeatVolumes[0]; h.Transform != mgl32.Translate3D(0, 5, 0).Mul4(mgl32.Scale3D(1.2, 2.5, 1.2)) || h.Strength != 1 || h.Size != .15 {
		t.Errorf("%+v", h)
	}
	p.play, p.skies.seconds = true, 10
	was := map[world.Entity]world.GlobalTransform{}
	s.Each([]core.ComponentID{world.GlobalTransformComponentID}, func(e world.Entity) bool {
		was[e] = *s.Get(e, world.GlobalTransformComponentID).(*world.GlobalTransform)
		return true
	})
	if h := draw(moved{s, was}).HeatVolumes; len(h) != 1 || h[0].Offset != (mgl32.Vec3{0, 12, 0}) || !p.skies.moving {
		t.Errorf("%+v", h)
	}
}
