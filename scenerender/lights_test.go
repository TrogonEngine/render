package scenerender

import (
	"image"
	"log/slog"
	"math"
	"testing"

	"github.com/go-gl/mathgl/mgl32"

	"github.com/trogonengine/core/contracts/gfx"
	"github.com/trogonengine/core/contracts/world"
)

// A rectangle light reaches the packet with its size, its sides and the
// entity's orientation: facing -Z, its height along +Y.
func TestExtractAreaLight(t *testing.T) {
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
	camera := gfx.DefaultCamera()
	s.at(mgl32.Vec3{0, 1, 5}, gfx.CameraComponentID, &camera)
	l := gfx.DefaultSceneLight()
	l.Type, l.Width, l.Height, l.TwoSided, l.Channels = 2, 2, .5, true, 5
	e := s.at(mgl32.Vec3{1, 3, 0}, gfx.SceneLightComponentID, &l)
	// Turned to face down: -Z becomes -Y, +Y becomes -Z.
	e[world.GlobalTransformComponentID].(*world.GlobalTransform).Rotation = mgl32.QuatRotate(-math.Pi/2, mgl32.Vec3{1, 0, 0})
	disc := gfx.DefaultSceneLight()
	disc.Type, disc.Color, disc.Temperature = 3, mgl32.Vec3{1, .5, 1}, 2700
	disc.Image, disc.Projector = 3, 2
	s.at(mgl32.Vec3{}, gfx.SceneLightComponentID, &disc)
	tube := gfx.DefaultSceneLight()
	tube.Type = 4
	s.at(mgl32.Vec3{}, gfx.SceneLightComponentID, &tube)
	moon, sun := gfx.DefaultSun(), gfx.DefaultSun()
	moon.Moon, moon.Shadows, moon.Channels = true, true, 2
	sun.Color = mgl32.Vec3{3, 2, 1}
	s.at(mgl32.Vec3{}, gfx.SunComponentID, &moon)
	s.at(mgl32.Vec3{}, gfx.SunComponentID, &sun)
	out := &gfx.FramePacket{}
	p.draw(nil, nil, s, out)
	if out.Sun.Color != sun.Color || out.Sun.Shadows || !out.Moon.Shadows || out.Moon.Color != (mgl32.Vec3{1, 1, 1}) || out.Moon.Channels != 2 {
		t.Errorf("sun %+v, moon %+v", out.Sun, out.Moon)
	}
	if len(out.Lights) != 3 {
		t.Fatalf("%d lights", len(out.Lights))
	}
	got := out.Lights[0]
	if got.Type != gfx.LightRect || got.Width != 2 || got.Height != .5 || got.Channels != 5 || !got.TwoSided || got.Position != (mgl32.Vec3{1, 3, 0}) ||
		got.Direction.Sub(mgl32.Vec3{0, -1, 0}).Len() > 1e-5 || got.Up.Sub(mgl32.Vec3{0, 0, -1}).Len() > 1e-5 {
		t.Errorf("rectangle %+v", got)
	}
	if d := out.Lights[1]; d.Type != gfx.LightDisc || d.Width != 1 || d.TwoSided || d.Image != 3 || d.Projector != 2 {
		t.Errorf("disc %+v", d)
	}
	if out.Lights[2].Type != gfx.LightTube {
		t.Errorf("tube %+v", out.Lights[2])
	}
	if warm, got := gfx.KelvinRGB(2700), out.Lights[1].Color; got != (mgl32.Vec3{warm[0], .5 * warm[1], warm[2]}) {
		t.Errorf("a 2700 K lamp is %v", got)
	}
}
