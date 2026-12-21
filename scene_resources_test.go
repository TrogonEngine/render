package render

import (
	"bytes"
	"slices"
	"testing"

	"github.com/go-gl/mathgl/mgl32"
	"github.com/trogonengine/core/contracts/gfx"
	"github.com/trogonengine/render/null"
)

func matchSceneRepack(t *testing.T, r *Renderer, s *Scene) {
	t.Helper()
	data, shapes := bytes.Clone(r.instData), bytes.Clone(r.morphs.data)
	order, batches, bounds := slices.Clone(r.order), slices.Clone(r.batches), slices.Clone(r.spheres)
	if err := r.Render(&s.packet); err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(data, r.instData) || !bytes.Equal(shapes, r.morphs.data) || !slices.Equal(order, r.order) || !slices.Equal(batches, r.batches) || !slices.Equal(bounds, r.spheres) {
		t.Fatalf("staging differs from repack: instances=%t morph=%t order=%t batches=%t bounds=%t", bytes.Equal(data, r.instData), bytes.Equal(shapes, r.morphs.data), slices.Equal(order, r.order), slices.Equal(batches, r.batches), slices.Equal(bounds, r.spheres))
	}
}

func TestSceneInsertRemoveRegroup(t *testing.T) {
	r, d := newRenderer(t, null.Config{}, Config{GPUInstances: true, AntiAliasing: AATemporal})
	defer closeAll(t, r, d)
	p := scenePacket(t, r, 1024)
	mat, err := r.CreateMaterial(&gfx.MaterialDesc{})
	if err != nil {
		t.Fatal(err)
	}
	for i := range p.Instances {
		p.Instances[i].Transform[12] = float32(i)
		p.Instances[i].MotionID = uint64(i + 1)
	}
	s := NewScene(p)
	draw := func(n int) {
		t.Helper()
		if _, err := r.RenderScene(s); err != nil || r.SceneStats().Prepared != n {
			t.Fatalf("%v %+v", err, r.SceneStats())
		}
	}
	draw(1024)
	v := s.Instance(101)
	v.Material = mat
	s.SetInstance(101, v)
	draw(1)
	s.Remove(407)
	draw(0)
	v.MotionID = 12000
	s.Insert(3, v)
	w := s.Instance(500)
	w.MotionID = 13000
	s.Insert(512, w)
	s.Remove(81)
	s.Remove(937)
	x := s.Instance(904)
	x.Transform[0] *= -1
	x.Material = mat
	s.SetInstance(904, x)
	draw(3)
	matchSceneRepack(t, r, s)
}

func TestScenePatchResources(t *testing.T) {
	r, d := newRenderer(t, null.Config{}, Config{GPUInstances: true})
	defer closeAll(t, r, d)
	p := scenePacket(t, r, 1024)
	p.Lights = []gfx.Light{{}}
	p.Decals = []gfx.Decal{{}}
	p.Probes = []gfx.ProbePlacement{{BoxMin: mgl32.Vec3{-1, -1, -15}, BoxMax: mgl32.Vec3{1, 1, 1}}}
	s := NewScene(p)
	if _, err := r.RenderScene(s); err != nil {
		t.Fatal(err)
	}
	light := p.Lights[0]
	light.Intensity = 1
	s.SetLight(0, light)
	decal := p.Decals[0]
	decal.Transform = mgl32.Ident4()
	s.SetDecal(0, decal)
	probe := p.Probes[0]
	probe.BoxMin[0] = 50
	s.SetProbe(0, probe)
	if drew, err := r.RenderScene(s); !drew || err != nil || r.GPUInstanceStats().Reused != 1024 {
		t.Fatal(err, drew, r.SceneStats())
	}
	matchSceneRepack(t, r, s)
}

func TestSceneSparseMorphs(t *testing.T) {
	r, d := newRenderer(t, null.Config{}, Config{GPUInstances: true, AntiAliasing: AATemporal})
	defer closeAll(t, r, d)
	if err := r.PrewarmBuiltins(); err != nil {
		t.Fatal(err)
	}
	mesh, err := r.CreateMesh(ball())
	if err != nil {
		t.Fatal(err)
	}
	p := packet([]gfx.MeshID{mesh}, 1024)
	for i := range p.Instances {
		p.Instances[i].Transform[14] = -8
		p.Instances[i].Morphs = p.AddMorphs([]float32{.5, .2})
	}
	p.Instances[6].Morphs = p.Instances[5].Morphs
	p.Instances[91].Morphs = p.Instances[5].Morphs
	p.Instances[6].MotionID = 17
	s := NewScene(p)
	if _, err := r.RenderScene(s); err != nil {
		t.Fatal(err)
	}
	s.SetMorph(10, gfx.MorphWeight{Weight: 1})
	s.SetMorph(10, gfx.MorphWeight{Weight: .25})
	s.SetMorph(73, gfx.MorphWeight{Target: 1, Weight: .4})
	if _, err := r.RenderScene(s); err != nil || r.SceneStats() != (SceneStats{Patched: 4}) {
		t.Fatal(err, r.SceneStats())
	}
	matchSceneRepack(t, r, s)
	if _, err := r.RenderScene(s); err != nil {
		t.Fatal(err)
	}
	s.SetMorph(10, gfx.MorphWeight{})
	if _, err := r.RenderScene(s); err != nil || r.SceneStats().Prepared != 1024 {
		t.Fatal("shape layout change missed", err, r.SceneStats())
	}
	matchSceneRepack(t, r, s)
}

func TestProbeEditAfterMoveAndRemoval(t *testing.T) {
	r, d := newRenderer(t, null.Config{}, Config{})
	defer closeAll(t, r, d)
	p := scenePacket(t, r, 513)
	for i := range p.Instances {
		p.Instances[i].Transform[12] = 500
	}
	p.Probes = []gfx.ProbePlacement{{BoxMin: mgl32.Vec3{-2, -2, -11}, BoxMax: mgl32.Vec3{2, 2, -8}}}
	s := NewScene(p)
	draw := func() {
		t.Helper()
		if _, err := r.RenderScene(s); err != nil {
			t.Fatal(err)
		}
	}
	draw()
	v := s.Instance(242)
	v.Transform[12] = 0
	s.SetInstance(242, v)
	draw()
	probe := p.Probes[0]
	probe.BoxMin[0] = 1
	s.SetProbe(0, probe)
	draw()
	if r.instData[int(r.scenes.slots[242])*instanceStride+80] != 0 {
		t.Fatal("old influence survived")
	}
	s.Remove(512)
	s.SetProbe(0, p.Probes[0])
	draw()
	matchSceneRepack(t, r, s)
}
