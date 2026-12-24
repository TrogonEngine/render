package scenerender

import (
	"log/slog"
	"testing"

	"github.com/go-gl/mathgl/mgl32"

	"github.com/trogonengine/core/contracts/gfx"
)

func TestExtractGrass(t *testing.T) {
	reg, _, s := morphScene(t, face(t, nil, nil))
	p := New(Config{Width: 64, Height: 36, Log: slog.New(slog.DiscardHandler)})
	p.reg, p.log, p.alpha, p.play = reg, p.cfg.Log, 1, true
	p.viewRect.Max.X, p.viewRect.Max.Y = 64, 36
	out := &gfx.FramePacket{}
	draw := func() *gfx.GrassField {
		out.Reset()
		p.skies.seconds = 3
		p.draw(nil, &uploads{}, played{s}, out)
		return &out.Grass
	}
	field, leg, wrong, camera := gfx.DefaultSceneGrass(), gfx.DefaultSceneGrassPusher(), gfx.SceneGrassPusher{Radius: -1, Strength: 1}, gfx.DefaultCamera()
	s.at(mgl32.Vec3{3, 2, 1}, gfx.CameraComponentID, &camera)
	s.at(mgl32.Vec3{1, 0, 4}, gfx.SceneGrassPusherComponentID, &leg)
	s.at(mgl32.Vec3{}, gfx.SceneGrassPusherComponentID, &wrong)
	if f := draw(); f.Size != 0 || len(out.GrassPushers) != 0 {
		t.Error("plants bend without a field")
	}
	s.at(mgl32.Vec3{}, gfx.SceneGrassComponentID, &field)
	f := draw()
	if f.Size != 32 || f.Seconds != 3 || f.Recovery != 4 || f.Center.Sub(mgl32.Vec3{3, 2, 1}).Len() > 1e-4 {
		t.Errorf("the field is %+v", *f)
	}
	if len(out.GrassPushers) != 1 || out.GrassPushers[0].At != (mgl32.Vec3{1, 0, 4}) || out.GrassPushers[0].Radius != .15 || out.GrassPushers[0].ID == 0 {
		t.Errorf("the pushers are %+v", out.GrassPushers)
	}
	leg.Up = true
	if draw(); len(out.GrassPushers) != 0 {
		t.Error("a leg in the air bends plants")
	}
}
