package dynamicgi

import (
	"testing"

	"github.com/go-gl/mathgl/mgl32"
	"github.com/trogonengine/core/contracts/gfx"
)

// A row of separate triangles, deliberately submitted out of spatial order.
// Every triangle has a ray through its interior and none hit a shared edge.
func refitRow() (gfx.FramePacket, Sources) {
	p, src := room()
	src.Meshes[1] = &gfx.MeshData{
		Vertices: []float32{0, 0, 0, 0, 0, 1, 1, 0, 0, 0, 0, 1, 0, 1, 0, 0, 0, 1},
		Indices:  []uint32{0, 1, 2},
	}
	for i := 1; i < 17; i++ {
		in := p.Instances[0]
		in.Transform = mgl32.Translate3D(float32(i*7%17), 0, 0)
		in.Color[0] = float32(i) / 16
		p.Instances = append(p.Instances, in)
	}
	return p, src
}

type rowHit struct {
	distance         float32
	albedo, emission vec
}

func rowHits(s *Scene) [20]rowHit {
	var hits [20]rowHit
	for j := range hits {
		o := vec{float32(j-1) + .25, .25, 10}
		i, distance := s.world.hit(o, vec{0, 0, -1}, 20, -1)
		if i >= 0 {
			tri := s.world.tris[i]
			hits[j] = rowHit{distance, tri.albedo, tri.emission}
		}
	}
	return hits
}

// Rebuilding can permute the triangles and nodes. Compare what each ray
// sees rather than its index in either tree.
func checkRow(t *testing.T, s *Scene, p *gfx.FramePacket, src Sources, want int) {
	t.Helper()
	fresh := sceneForTest(t, 1)
	for _, scene := range []*Scene{s, fresh} {
		if err := scene.prepare(p, src, 1); err != nil {
			t.Fatal(err)
		}
	}
	got, rebuilt := rowHits(s), rowHits(fresh)
	count := 0
	for j, h := range got {
		if h != rebuilt[j] {
			t.Fatalf("panel %d saw %+v, rebuilt scene saw %+v", j-1, h, rebuilt[j])
		}
		if h.distance != 0 {
			count++
		}
	}
	if count != want {
		t.Fatalf("hit %d triangles, want %d", count, want)
	}
}

func TestSceneRefitMatchesRebuild(t *testing.T) {
	p, src := refitRow()
	s := sceneForTest(t, 1)
	checkRow(t, s, &p, src, 17)
	moving := &p.Instances[0]
	for _, x := range []float32{18, -1, 0} {
		moving.Transform = mgl32.Translate3D(x, 0, 1)
		checkRow(t, s, &p, src, 17)
	}
	moving.Color[1] = .25
	checkRow(t, s, &p, src, 17)
	replacement := *src.Materials[2]
	replacement.Params.Emissive = vec{2, 1, 0}
	replacement.Alpha = gfx.AlphaMask
	src.Materials[2] = &replacement
	checkRow(t, s, &p, src, 17)

	moving.Color[3] = .1
	checkRow(t, s, &p, src, 16)
	// Exchange the hidden triangle without changing the total face count.
	moving.Color[3], p.Instances[5].Color[3] = 1, .1
	checkRow(t, s, &p, src, 16)
	moving.Transform = mgl32.Scale3D(0, 1, 1)
	checkRow(t, s, &p, src, 15)
	moving.Transform = mgl32.Ident4()
	p.Instances[5].Color[3] = 1
	checkRow(t, s, &p, src, 17)

	reloaded := *src.Meshes[1]
	reloaded.Vertices = append([]float32(nil), reloaded.Vertices...)
	reloaded.Vertices[2] = 2
	src.Meshes[1] = &reloaded
	checkRow(t, s, &p, src, 17)
}

func TestSceneRefitSharedAnimation(t *testing.T) {
	p, src := refitRow()
	m := *src.Meshes[1]
	m.Skin = make([]gfx.Influence, 3)
	for i := range m.Skin {
		m.Skin[i].Weights[0] = 1
	}
	m.Morphs = []gfx.MorphTarget{{Vertices: []uint32{0}, Position: [][3]float32{{0, 0, 2}}}}
	src.Meshes[3] = &m
	palette, joints := p.AddPalette(1)
	joints[0] = mgl32.Ident4()
	weights := p.AddMorphs([]float32{.5})
	for _, i := range []int{0, 12} {
		in := &p.Instances[i]
		in.Mesh, in.Palette, in.Morphs = 3, palette, weights
	}
	s := sceneForTest(t, 1)
	// The rays hit the two outermost panels with barycentric weight .5
	// on the morphed vertex. The intervening panels stay put.
	checkPose := func(distance float32) {
		t.Helper()
		checkRow(t, s, &p, src, 17)
		hits := rowHits(s)
		if hits[1].distance != distance || hits[17].distance != distance || hits[9].distance != 10 {
			t.Fatalf("unexpected left, right and middle depths %g, %g, %g", hits[1].distance, hits[17].distance, hits[9].distance)
		}
	}
	checkPose(9.5)
	joints[0] = mgl32.Translate3D(0, 0, 3)
	checkPose(6.5)
	p.Morphs[0].Weight = -1
	checkPose(8)
}

func TestSceneRefitFailureLeavesPreviousHits(t *testing.T) {
	p, src := refitRow()
	s := sceneForTest(t, 1)
	checkRow(t, s, &p, src, 17)
	before := rowHits(s)
	p.Instances[0].Transform = mgl32.Translate3D(18, 0, 1)
	p.Instances[16].Submesh = 1
	if err := s.prepare(&p, src, 1); err == nil || before != rowHits(s) {
		t.Fatal("invalid late submesh must leave the previous geometry intact", err)
	}
	p.Instances[16].Submesh = 0
	p.Lights = []gfx.Light{{Intensity: -1}}
	if err := s.prepare(&p, src, 1); err == nil || before != rowHits(s) {
		t.Fatal("invalid lamp must leave the previous geometry intact", err)
	}
	p.Lights = nil
	checkRow(t, s, &p, src, 17)
}

func TestSceneRefitOrderAndBounds(t *testing.T) {
	p, src := refitRow()
	// The first instance starts to the right of the second. Place it on
	// top of the second so traversal visits the later instance first.
	p.Instances[0].Transform = mgl32.Translate3D(8.5, 0, 0)
	s := sceneForTest(t, 1)
	update := func() {
		t.Helper()
		if err := s.prepare(&p, src, 3); err != nil {
			t.Fatal(err)
		}
	}
	update()
	w := &s.world
	if w.slots[0].tri <= w.slots[1].tri {
		t.Fatal("fixture did not reverse input order")
	}
	p.Instances[0].Transform = p.Instances[1].Transform
	update()
	if len(w.changedTris) != 1 || len(w.changedNodes) == 0 || len(w.changedNodes) >= len(w.nodes) {
		t.Fatalf("expected sparse refit, got triangles %v nodes %v", w.changedTris, w.changedNodes)
	}
	o, d := vec{7.25, .25, 10}, vec{0, 0, -1}
	if i, _ := w.hit(o, d, 20, -1); i != w.slots[0].tri {
		t.Fatalf("coincident hit %d want %d", i, w.slots[0].tri)
	}
	if i, _ := w.hit(o, d, 10, -1); i >= 0 {
		t.Fatal("hit at excluded distance")
	}
	oldArea := w.buildArea
	p.Instances[0].Transform = mgl32.Translate3D(10000, 0, 0)
	update()
	if w.buildArea <= oldArea || w.buildArea != w.area {
		t.Fatal("excessive tree growth did not trigger a rebuild")
	}
	p.Instances[0].Transform = mgl32.Translate3D(10001, 0, 0)
	update()
	if i, _ := w.hit(vec{10001.25, .25, 10}, d, 20, -1); i != w.slots[0].tri {
		t.Fatal("lost source mapping after rebuild")
	}
}

func TestSceneUnusedAnimationKeepsConvergedGrid(t *testing.T) {
	p, src := room()
	s := sceneForTest(t, 1)
	if left, err := s.Update(&p, src, 3); err != nil || left != 0 {
		t.Fatal(left, err)
	}
	v := s.Volume()
	p.Joints = []mgl32.Mat4{mgl32.Ident4()}
	p.Morphs = []gfx.MorphWeight{{Weight: 1}}
	if left, err := s.Update(&p, src, 1); err != nil || left != 0 || s.Volume() != v {
		t.Fatal("unreferenced animation caused a new probe sweep", left, err)
	}
}
