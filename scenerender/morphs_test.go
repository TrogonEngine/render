package scenerender

import (
	"log/slog"
	"math"
	"slices"
	"testing"
	"uuid"

	"github.com/go-gl/mathgl/mgl32"

	"github.com/trogonengine/core/contracts/assets"
	"github.com/trogonengine/core/contracts/gfx"
	"github.com/trogonengine/core/contracts/world"
	"github.com/trogonengine/render/testscene"
)

// meshes is a registry with one mesh, and a renderer that takes it.
type meshes struct {
	emptyRegistry
	mesh *assets.Mesh
	rev  uint32
}

func (m *meshes) Status(assets.Handle) assets.Status {
	return assets.Status{State: assets.StateReady, Revision: m.rev}
}
func (m *meshes) Mesh(assets.Handle) (*assets.Mesh, bool) { return m.mesh, true }

type uploads struct {
	gfx.Renderer
	last gfx.MeshData
}

func (u *uploads) CreateMesh(m *gfx.MeshData) (gfx.MeshID, error) { u.last = *m; return 7, nil }
func (*uploads) DestroyMesh(gfx.MeshID) error                     { return nil }

// face is a triangle with two submeshes and the given targets, each at its
// default weight.
func face(t testing.TB, names []string, defaults []float32) *assets.Mesh {
	t.Helper()
	m := testscene.MeshAsset(&gfx.MeshData{Label: "face", Vertices: []float32{0, 0, 0, 0, 0, 1, 1, 0, 0, 0, 0, 1, 0, 1, 0, 0, 0, 1}, Indices: []uint32{0, 1, 2, 0, 1, 2}})
	m.Submeshes = []assets.Submesh{{IndexCount: 3, Bounds: m.Bounds}, {FirstIndex: 3, IndexCount: 3, Bounds: m.Bounds}}
	for i, n := range names {
		mt, err := assets.NewMorphTarget(n, defaults[i], [][3]float32{{0, 1, 0}, {}, {0, 0, 1}}, nil, nil)
		if err != nil {
			t.Fatal(err)
		}
		m.Morphs = append(m.Morphs, mt)
	}
	return m
}

func morphScene(t testing.TB, m *assets.Mesh) (*meshes, func() *gfx.FramePacket, *entities) {
	t.Helper()
	reg := &meshes{mesh: m, rev: 1}
	r := &uploads{}
	p := New(Config{Log: slog.New(slog.DiscardHandler)})
	p.reg, p.log, p.alpha = reg, p.cfg.Log, 1
	s := &entities{types: world.NewTypes()}
	for _, c := range append(skyComponents(), []world.ComponentType{world.Define[gfx.MeshInstance](gfx.MeshInstance{}), world.Define[gfx.SceneLight](gfx.DefaultSceneLight()),
		world.Define[gfx.Camera](gfx.DefaultCamera()), world.Define[gfx.Sun](gfx.DefaultSun()), world.Define[gfx.SceneFog](gfx.DefaultSceneFog()),
		world.Define[gfx.SceneDecal](gfx.DefaultSceneDecal()), world.Define[gfx.SceneLens](gfx.DefaultSceneLens()),
		world.Define[gfx.MorphWeights](gfx.DefaultMorphWeights()), world.Define[gfx.SceneImpostor](gfx.DefaultSceneImpostor()), world.Define[gfx.CapsuleShadow](gfx.DefaultCapsuleShadow()), world.Define[gfx.SceneClipPlay](gfx.DefaultSceneClipPlay()), world.Define[gfx.SceneCloth](gfx.DefaultSceneCloth()), world.Define[gfx.SceneClothCollider](gfx.DefaultSceneClothCollider()), world.Define[gfx.SceneTracks](gfx.DefaultSceneTracks()), world.Define[gfx.SceneTrackSource](gfx.DefaultSceneTrackSource()), world.Define[gfx.SceneGrass](gfx.DefaultSceneGrass()), world.Define[gfx.SceneGrassPusher](gfx.DefaultSceneGrassPusher()), world.Define[gfx.SceneHairVolume](gfx.DefaultSceneHairVolume()), world.Define[gfx.ScenePortal](gfx.DefaultScenePortal()), world.Define[gfx.SceneScreen](gfx.DefaultSceneScreen()), world.Define[gfx.SceneVideo](gfx.DefaultSceneVideo()), world.Define[gfx.SceneVolume](gfx.DefaultSceneVolume()), world.Define[world.GlobalTransform](world.GlobalTransform{})}...) {
		if err := s.types.Add(c); err != nil {
			t.Fatal(err)
		}
	}
	out := &gfx.FramePacket{}
	return reg, func() *gfx.FramePacket {
		out.Reset()
		p.draw(nil, r, s, out)
		return out
	}, s
}

func morphWeights(t testing.TB, names ...string) *gfx.MorphWeights {
	t.Helper()
	w, err := gfx.NewMorphWeights(names...)
	if err != nil {
		t.Fatal(err)
	}
	return &w
}

// The weights of a scene reach the targets by name, over the defaults of the
// mesh, and the submeshes of an entity share them.
func TestExtractMorphs(t *testing.T) {
	reg, draw, s := morphScene(t, face(t, []string{"smile", "blink", "frown"}, []float32{0, .25, 0}))
	mi := gfx.DefaultMeshInstance()
	mi.Mesh = uuid.UUID{15: 1}
	for range 4 {
		s.at(mgl32.Vec3{}, gfx.MeshInstanceComponentID, &mi)
	}
	// Entity 0 has no component. The others name the targets in their own
	// order, with one that the mesh does not have.
	a, b, none := morphWeights(t, "frown", "wink", "smile"), morphWeights(t, "blink"), gfx.DefaultMorphWeights()
	a.Set("frown", -.5)
	a.Set("wink", 1)
	a.Set("smile", .75)
	s.all[1][gfx.MorphWeightsComponentID] = a
	s.all[2][gfx.MorphWeightsComponentID] = b // blink at 0, not at its default
	s.all[3][gfx.MorphWeightsComponentID] = &none
	want := func(what string, all ...[]gfx.MorphWeight) {
		t.Helper()
		out := draw()
		if len(out.Instances) != 2*len(all) {
			t.Fatalf("%s: %d instances", what, len(out.Instances))
		}
		for i, w := range all {
			x, y := out.Instances[2*i].Morphs, out.Instances[2*i+1].Morphs
			if x != y {
				t.Errorf("%s: the submeshes of entity %d have weights %v and %v", what, i, x, y)
			}
			if got := out.Morphs[x.First:][:x.Count]; !slices.Equal(got, w) {
				t.Errorf("%s: entity %d has weights %v, want %v", what, i, got, w)
			}
		}
	}
	blink := []gfx.MorphWeight{{Target: 1, Weight: .25}}
	want("at first", blink, []gfx.MorphWeight{{Target: 0, Weight: .75}, {Target: 1, Weight: .25}, {Target: 2, Weight: -.5}}, nil, blink)

	// A reload may move the names.
	reg.mesh, reg.rev = face(t, []string{"frown", "smile"}, []float32{0, 0}), 2
	want("reloaded", nil, []gfx.MorphWeight{{Target: 0, Weight: -.5}, {Target: 1, Weight: .75}}, nil, nil)
	reg.mesh, reg.rev = face(t, nil, nil), 3
	want("without targets", nil, nil, nil, nil)
}

// Extraction does not allocate, whatever the weights do.
func TestExtractMorphsAllocs(t *testing.T) {
	_, draw, s := morphScene(t, face(t, []string{"a", "b", "c"}, []float32{0, 0, 1}))
	mi := gfx.DefaultMeshInstance()
	mi.Mesh = uuid.UUID{15: 1}
	w := morphWeights(t, "b", "a")
	for range 20 {
		s.at(mgl32.Vec3{}, gfx.MeshInstanceComponentID, &mi)[gfx.MorphWeightsComponentID] = w
	}
	draw()
	tick := 0
	if n := testing.AllocsPerRun(50, func() {
		tick++
		w.SetAt(0, float32(math.Sin(float64(tick))))
		draw()
	}); n != 0 {
		t.Errorf("%v allocations", n)
	}
}

func TestMorphMotionAcrossRestFrames(t *testing.T) {
	reg, draw, s := morphScene(t, face(t, []string{"smile"}, []float32{0}))
	mi := gfx.DefaultMeshInstance()
	mi.Mesh = uuid.UUID{15: 1}
	w := morphWeights(t, "smile")
	for range 2 {
		s.at(mgl32.Vec3{}, gfx.MeshInstanceComponentID, &mi)[gfx.MorphWeightsComponentID] = w
	}
	rest := slices.Clone(draw().Instances)
	if len(rest) != 4 {
		t.Fatalf("expected four parts, got %d", len(rest))
	}
	seen := make(map[uint64]bool)
	for _, in := range rest {
		if in.Morphs.Count != 0 || in.MotionID == 0 || seen[in.MotionID] {
			t.Fatalf("missing or duplicate rest pose: %+v", in)
		}
		seen[in.MotionID] = true
	}
	for _, weight := range []float32{1, 0} {
		w.Set("smile", weight)
		for i, in := range draw().Instances {
			if in.MotionID != rest[i].MotionID || in.Morphs.Count != uint32(weight) {
				t.Fatalf("part %d changed identity at weight %v: %+v", i, weight, in)
			}
		}
	}
	reg.mesh, reg.rev = face(t, nil, nil), 2
	for _, in := range draw().Instances {
		if in.MotionID != 0 {
			t.Fatal("rigid scenery enrolled in animation motion")
		}
	}
}
