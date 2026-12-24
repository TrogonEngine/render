package scenerender

import (
	"log/slog"
	"testing"

	"github.com/go-gl/mathgl/mgl32"

	"github.com/trogonengine/core/contracts/gfx"
	"github.com/trogonengine/core/contracts/world"
)

func TestExtractHairVolume(t *testing.T) {
	reg, _, s := morphScene(t, face(t, nil, nil))
	p := New(Config{Width: 64, Height: 36, Log: slog.New(slog.DiscardHandler)})
	p.reg, p.log, p.alpha = reg, p.cfg.Log, 1
	p.viewRect.Max.X, p.viewRect.Max.Y = 64, 36
	head, wrong := gfx.DefaultSceneHairVolume(), gfx.SceneHairVolume{}
	turn := mgl32.QuatRotate(.5, mgl32.Vec3{0, 1, 0})
	s.at(mgl32.Vec3{1, 2, 3}, gfx.SceneHairVolumeComponentID, &head)[world.GlobalTransformComponentID].(*world.GlobalTransform).Rotation = turn
	s.at(mgl32.Vec3{}, gfx.SceneHairVolumeComponentID, &wrong)
	out := &gfx.FramePacket{}
	p.draw(nil, &uploads{}, s, out)
	if len(out.HairVolumes) != 1 || out.HairVolumes[0] != (gfx.HairVolume{Center: mgl32.Vec3{1, 2, 3}, Rotation: turn, Radius: .2}) {
		t.Errorf("the volumes are %+v", out.HairVolumes)
	}
}
