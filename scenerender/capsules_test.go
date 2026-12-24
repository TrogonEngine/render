package scenerender

import (
	"log/slog"
	"testing"
	"uuid"

	"github.com/go-gl/mathgl/mgl32"

	"github.com/trogonengine/core/contracts/gfx"
	"github.com/trogonengine/core/contracts/world"
	"github.com/trogonengine/render/testscene"
)

// post is an upright cylinder of 24 points, half on each of two joints.
func post() (gfx.MeshData, []gfx.Influence) {
	m := gfx.MeshData{Label: "post", Indices: []uint32{0, 1, 2}}
	var skin []gfx.Influence
	for y := range 6 {
		for _, c := range [4][2]float32{{.2, 0}, {0, .2}, {-.2, 0}, {0, -.2}} {
			m.Vertices = append(m.Vertices, c[0], float32(y)*.4, c[1], 0, 1, 0)
			skin = append(skin, gfx.Influence{Joints: [4]uint16{uint16(y / 3)}, Weights: [4]float32{1}})
		}
	}
	return m, skin
}

// A gfx.capsule_shadow hangs a capsule on each joint of the mesh beside it,
// and moves them with the pose.
func TestCapsuleShadowComponent(t *testing.T) {
	data, skin := post()
	pose := []mgl32.Mat4{mgl32.Ident4(), mgl32.Translate3D(1, 0, 0)}
	for _, skinned := range []bool{true, false} {
		cfg := Config{Log: slog.New(slog.DiscardHandler)}
		if skinned {
			cfg.Skin = func(uuid.UUID) []gfx.Influence { return skin }
			cfg.Pose = func(uuid.UUID) []mgl32.Mat4 { return pose }
		}
		p := New(cfg)
		p.reg, p.log, p.alpha = &meshes{mesh: testscene.MeshAsset(&data), rev: 1}, p.cfg.Log, 1
		s := &entities{types: world.NewTypes()}
		for _, c := range []world.ComponentType{world.Define[gfx.MeshInstance](gfx.MeshInstance{}), world.Define[gfx.CapsuleShadow](gfx.DefaultCapsuleShadow()), world.Define[gfx.SceneClipPlay](gfx.DefaultSceneClipPlay()), world.Define[gfx.SceneCloth](gfx.DefaultSceneCloth()), world.Define[gfx.SceneClothCollider](gfx.DefaultSceneClothCollider()), world.Define[gfx.SceneTracks](gfx.DefaultSceneTracks()), world.Define[gfx.SceneTrackSource](gfx.DefaultSceneTrackSource()), world.Define[gfx.SceneGrass](gfx.DefaultSceneGrass()), world.Define[gfx.SceneGrassPusher](gfx.DefaultSceneGrassPusher()), world.Define[gfx.SceneHairVolume](gfx.DefaultSceneHairVolume()), world.Define[gfx.ScenePortal](gfx.DefaultScenePortal()), world.Define[gfx.SceneScreen](gfx.DefaultSceneScreen()), world.Define[gfx.SceneVideo](gfx.DefaultSceneVideo()), world.Define[gfx.SceneVolume](gfx.DefaultSceneVolume()),
			world.Define[gfx.SceneLight](gfx.SceneLight{}), world.Define[gfx.Camera](gfx.Camera{}), world.Define[gfx.Sun](gfx.Sun{}), world.Define[gfx.SceneFog](gfx.SceneFog{}),
			world.Define[gfx.SceneDecal](gfx.SceneDecal{}), world.Define[gfx.SceneLens](gfx.SceneLens{}), world.Define[gfx.MorphWeights](gfx.MorphWeights{}), world.Define[gfx.SceneImpostor](gfx.SceneImpostor{}),
			world.Define[world.GlobalTransform](world.GlobalTransform{})} {
			if err := s.types.Add(c); err != nil {
				t.Fatal(err)
			}
		}
		mi := gfx.DefaultMeshInstance()
		mi.Mesh[15] = 1
		shadow := gfx.DefaultCapsuleShadow()
		shadow.Scale, shadow.Strength = 2, .5
		e := s.at(mgl32.Vec3{0, 10, 0}, gfx.MeshInstanceComponentID, &mi)
		out := &gfx.FramePacket{}
		draw := func() []gfx.Capsule {
			out.Reset()
			p.draw(nil, &uploads{}, s, out)
			return out.Capsules
		}
		if len(draw()) != 0 {
			t.Fatal("capsules without the component")
		}
		e[gfx.CapsuleShadowComponentID] = &shadow
		caps := draw()
		want := 1
		if skinned {
			want = 2
		}
		if len(caps) != want {
			t.Fatalf("skinned %v: %d capsules, want %d", skinned, len(caps), want)
		}
		top := caps[want-1]
		if c := top.A.Add(top.B).Mul(.5); skinned && !c.ApproxEqualThreshold(mgl32.Vec3{1, 11.6, 0}, 1e-3) || !skinned && !c.ApproxEqualThreshold(mgl32.Vec3{0, 11, 0}, 1e-3) {
			t.Errorf("skinned %v: the capsule is at %v", skinned, c)
		}
		if top.Radius < .39 || top.Radius > .41 || top.Strength != .5 || top.Light != shadow.Light || top.Angle != shadow.Angle {
			t.Errorf("skinned %v: capsule %+v", skinned, top)
		}
		if !p.snapshot.transient {
			t.Error("the snapshot is kept, without the capsules")
		}
		shadow.Strength = 0
		if len(draw()) != 0 {
			t.Error("a shadow without strength draws")
		}
	}
}
