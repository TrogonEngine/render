package scenerender

import (
	"log/slog"
	"testing"

	"github.com/go-gl/mathgl/mgl32"

	"github.com/trogonengine/core"
	"github.com/trogonengine/core/contracts/gfx"
	"github.com/trogonengine/core/contracts/world"
)

func TestExtractTracks(t *testing.T) {
	reg, _, s := morphScene(t, face(t, nil, nil))
	p := New(Config{Width: 64, Height: 36, Log: slog.New(slog.DiscardHandler)})
	p.reg, p.log, p.alpha, p.play = reg, p.cfg.Log, 1, true
	p.viewRect.Max.X, p.viewRect.Max.Y = 64, 36
	out := &gfx.FramePacket{}
	draw := func(seconds float64) {
		out.Reset()
		p.skies.seconds = seconds
		p.draw(nil, &uploads{}, played{s}, out)
	}
	field, wheel, broken := gfx.DefaultSceneTracks(), gfx.DefaultSceneTrackSource(), gfx.DefaultSceneTrackSource()
	wheel.Shape, broken.Shape = core.MustText("box"), core.MustText("square")
	field.Fill = 6
	camera := gfx.DefaultCamera()
	s.at(mgl32.Vec3{3, 2, 1}, gfx.CameraComponentID, &camera)
	source := s.at(mgl32.Vec3{0, 0, 0}, gfx.SceneTrackSourceComponentID, &wheel)
	s.at(mgl32.Vec3{0, 0, 0}, gfx.SceneTrackSourceComponentID, &broken)
	draw(0)
	if out.Trails.Size != 0 || len(out.TrailStamps) != 0 {
		t.Error("tracks without a field")
	}
	s.at(mgl32.Vec3{}, gfx.SceneTracksComponentID, &field)
	g := source[world.GlobalTransformComponentID].(*world.GlobalTransform)
	g.Rotation = mgl32.QuatRotate(.5, mgl32.Vec3{0, 1, 0})
	for i := range 5 {
		g.Position[0] = float32(i) * .1
		draw(float64(i) * .1)
	}
	if f := out.Trails; f.Size != 25 || f.Seconds != .4 || f.Center.Sub(mgl32.Vec3{3, 2, 1}).Len() > 1e-4 || mgl32.Abs(f.Fill-.0001) > 1e-7 {
		t.Errorf("the field is %+v", f)
	}
	if n := len(out.TrailStamps); n != 5 {
		t.Fatalf("%d stamps", n)
	}
	last := out.TrailStamps[4]
	if last.Shape != gfx.TrailBox || last.From[0] != .3 || last.To[0] != .4 || mgl32.Abs(last.Heading-.5) > 1e-4 || last.Half != (mgl32.Vec2{.055, .15}) {
		t.Errorf("the last stamp is %+v", last)
	}
	wheel.Up = true
	g.Position[0] = .6
	if draw(.5); len(out.TrailStamps) != 5 {
		t.Error("a wheel in the air leaves a track")
	}
}
