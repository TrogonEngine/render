package render

import (
	"bytes"
	"math/rand/v2"
	"slices"
	"testing"

	"github.com/go-gl/mathgl/mgl32"
	"github.com/trogonengine/core/contracts/gfx"
	"github.com/trogonengine/render/null"
)

func TestRetainedPacketSplice(t *testing.T) {
	r, d := newRenderer(t, null.Config{}, Config{GPUInstances: true})
	defer closeAll(t, r, d)
	p := scenePacket(t, r, 1024)
	for i := range p.Instances {
		p.Instances[i].Transform[12] = float32(i)
	}
	scene := NewScene(p)
	draw := func(want int) {
		t.Helper()
		if _, err := r.RenderScene(scene); err != nil || r.SceneStats().Prepared != want {
			t.Fatal(err, r.SceneStats())
		}
	}
	draw(1024)
	p.Instances = slices.Insert(p.Instances, 5, p.Instances[164], p.Instances[169], p.Instances[190])
	scene.Replace(p)
	draw(3)
	p.Instances = slices.Delete(p.Instances, 240, 269)
	scene.Replace(p)
	draw(0)
	matchSceneRepack(t, r, scene)
}

func TestRetainedMixedRestructure(t *testing.T) {
	r, d := newRenderer(t, null.Config{}, Config{GPUInstances: true, AntiAliasing: AATemporal})
	defer closeAll(t, r, d)
	p := scenePacket(t, r, 300)
	mesh, err := r.CreateMesh(bent(ball()))
	if err != nil {
		t.Fatal(err)
	}
	mat, err := r.CreateMaterial(&gfx.MaterialDesc{})
	if err != nil {
		t.Fatal(err)
	}
	pal, joints := p.AddPalette(2)
	joints[0], joints[1] = mgl32.Ident4(), mgl32.Ident4()
	shape := p.AddMorphs([]float32{.5})
	for i := range p.Instances {
		in := &p.Instances[i]
		in.Transform[12] = float32(i)
		if i%15 == 0 {
			in.Mesh = mesh
			in.Palette = pal
			in.Morphs = shape
			in.MotionID = uint64(i + 1)
		}
	}
	s := NewScene(p)
	draw := func() {
		t.Helper()
		if _, err := r.RenderScene(s); err != nil {
			t.Fatal(err)
		}
	}
	draw()
	rng := rand.New(rand.NewPCG(187, 921))
	for frame := range 32 {
		for range 4 {
			i := rng.IntN(s.Len())
			v := s.Instance(i)
			switch rng.IntN(5) {
			case 0:
				s.Remove(i)
			case 1:
				v.MotionID = 0
				s.Insert(rng.IntN(s.Len()+1), v)
			case 2:
				v.Material = mat
				v.Transform[0] *= -1
				s.SetInstance(i, v)
			case 3:
				s.RemoveSwap(i)
			case 4:
				v.MotionID = 0
				v.Transform[13]++
				s.Add(v)
			}
		}
		s.SetJoint(0, mgl32.Translate3D(0, float32(frame), 0))
		s.SetMorph(0, gfx.MorphWeight{Weight: .5 + float32(frame)/100})
		draw()
		if r.GPUInstanceStats().Reused < 150 {
			t.Fatal("discarded stable meshes", frame, r.SceneStats())
		}
		if frame%4 == 3 {
			matchSceneRepack(t, r, s)
			draw()
		}
	}
}

func TestRetainedOceanRayRefit(t *testing.T) {
	r, d := newRenderer(t, null.Config{}, Config{})
	defer closeAll(t, r, d)
	p := scenePacket(t, r, 512)
	o, err := r.NewOcean(OceanConfig{Grid: 16, RayTracing: true})
	if err != nil {
		t.Fatal(err)
	}
	defer o.Close()
	if err := o.Append(p, OceanFrame{}); err != nil {
		t.Fatal(err)
	}
	p.Environment.RayTracing = true
	settle(t, r, p)
	s := NewScene(p)
	if _, err := r.RenderScene(s); err != nil {
		t.Fatal(err)
	}
	start := bytes.Clone(r.rt.poses.tris)
	p.Instances = p.Instances[:512]
	if err := o.Append(p, OceanFrame{Seconds: .25}); err != nil {
		t.Fatal(err)
	}
	s.Replace(p)
	if _, err := r.RenderScene(s); err != nil {
		t.Fatal(err)
	}
	if bytes.Equal(start, r.rt.poses.tris) || r.RayInstancesVisited() != 1 {
		t.Fatal("missing wave refit", r.RayInstancesVisited())
	}
	updated := bytes.Clone(r.rt.poses.tris)
	r.rt.poses.valid = 0
	if err := r.Render(p); err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(updated, r.rt.poses.tris) {
		t.Fatal("wave triangles differ from rebuild")
	}
}

func TestRetainedDenseChanges(t *testing.T) {
	r, d := newRenderer(t, null.Config{}, Config{GPUInstances: true, GPUShadowCulling: true})
	defer closeAll(t, r, d)
	p := scenePacket(t, r, 2048)
	p.Sun.Shadows = true
	s := NewScene(p)
	if _, err := r.RenderScene(s); err != nil {
		t.Fatal(err)
	}
	for _, n := range []int{1024, 2048, 1} {
		for j := range n {
			// Scramble the input order across both mesh batches.
			i := (j * 1031) % s.Len()
			in := s.Instance(i)
			in.Transform[12]++
			s.SetInstance(i, in)
			in.Color[0] *= .25
			s.SetInstance(i, in)
		}
		if _, err := r.RenderScene(s); err != nil || r.SceneStats() != (SceneStats{Patched: n}) || int(r.GPUInstanceStats().Reused) != s.Len()-n {
			t.Fatal(n, err, r.SceneStats(), r.GPUInstanceStats())
		}
	}
	matchSceneRepack(t, r, s)
}

func TestRetainedBillboardStream(t *testing.T) {
	r, d := newRenderer(t, null.Config{}, Config{GPUInstances: true})
	defer closeAll(t, r, d)
	p := scenePacket(t, r, 700)
	p.Views = append(p.Views, p.Views[0])
	p.Looks = []gfx.ParticleLook{{}}
	q := gfx.Billboard{Position: mgl32.Vec3{0, 0, -5}, Color: mgl32.Vec4{1, 1, 1, 1}, HalfSize: mgl32.Vec2{1, 1}, Look: 1}
	s := NewScene(p)
	if _, err := r.RenderScene(s); err != nil {
		t.Fatal(err)
	}
	original := bytes.Clone(r.instData)
	draw := func(n int) {
		t.Helper()
		s.Replace(p)
		if drew, err := r.RenderScene(s); err != nil || !drew || r.SceneStats().Prepared != 0 || int(r.GPUInstanceStats().Reused) != s.Len() {
			t.Fatalf("billboards discarded mesh batches: %v %v %+v %+v", drew, err, r.SceneStats(), r.GPUInstanceStats())
		}
		if got := len(r.instData); got != len(original)+n*instanceStride || !bytes.Equal(original, r.instData[:len(original)]) || got != r.instValid {
			t.Fatal(got, r.instValid, n)
		}
	}
	p.Billboards = []gfx.Billboard{q}
	draw(2)
	p.Views[0].View[12] = 80
	draw(1)
	p.Views[0].View[12] = 0
	p.Billboards[0].Age = .5
	p.Looks[0].Params[1] = .75
	draw(2)
	// Capacity growth may replace the GPU buffer, but the mesh layout
	// should remain intact even then.
	for range 200 {
		p.Billboards = append(p.Billboards, q)
	}
	draw(402)
	p.Billboards = nil
	draw(0)
	if len(r.quadRuns) != 0 || len(r.quadLayers) != 0 {
		t.Fatal("stale billboard order")
	}
	p.Billboards = []gfx.Billboard{q}
	draw(2)
	matchSceneRepack(t, r, s)
}

func TestRetainedEditedSplice(t *testing.T) {
	r, d := newRenderer(t, null.Config{}, Config{GPUInstances: true})
	defer closeAll(t, r, d)
	p := scenePacket(t, r, 1024)
	s := NewScene(p)
	if _, err := r.RenderScene(s); err != nil {
		t.Fatal(err)
	}
	for _, add := range []bool{true, false} {
		if add {
			p.Instances = slices.Insert(p.Instances, 9, p.Instances[2])
		} else {
			p.Instances = slices.Delete(p.Instances, 9, 10)
		}
		p.Instances[0].Transform[12]++
		p.Instances[len(p.Instances)-1].Transform[12]++
		s.Replace(p)
		if _, err := r.RenderScene(s); err != nil || r.SceneStats().Prepared > 3 {
			t.Fatal(add, err, r.SceneStats())
		}
		if !slices.Equal(s.packet.Instances, p.Instances) {
			t.Fatal("lost edits")
		}
	}
	matchSceneRepack(t, r, s)
}

func TestRetainedDensePublication(t *testing.T) {
	r, d := newRenderer(t, null.Config{}, Config{RedrawOnChange: true, GPUInstances: true})
	defer closeAll(t, r, d)
	p := scenePacket(t, r, 1024)
	var pk gfx.Packets
	publish := func(edits []int) {
		t.Helper()
		*pk.Back() = *p
		r.TrackInstanceChanges(&pk, edits)
		pk.Publish()
		front, _ := pk.Front()
		if _, err := r.drawScene(r.publishedScene(&pk, front), front); err != nil {
			t.Fatal(err)
		}
	}
	publish(nil)
	edits := make([]int, 512)
	for i := range edits {
		edits[i] = 2 * i
		p.Instances[2*i].Transform[12] += 2
	}
	publish(edits)
	if r.ReconciledInstances() != 512 || r.SceneStats() != (SceneStats{Patched: 512}) {
		t.Fatal(r.ReconciledInstances(), r.SceneStats())
	}
	matchSceneRepack(t, r, &r.scenes.automatic)
}

func TestRetainedBillboardRetry(t *testing.T) {
	r, d := newRenderer(t, null.Config{}, Config{GPUInstances: true})
	defer closeAll(t, r, d)
	p := scenePacket(t, r, 320)
	p.Billboards = []gfx.Billboard{{Position: mgl32.Vec3{0, 0, -3}, HalfSize: mgl32.Vec2{1, 1}, Look: 1}}
	p.Looks = []gfx.ParticleLook{{}}
	s := NewScene(p)
	if _, err := r.RenderScene(s); err != nil {
		t.Fatal(err)
	}
	w := &instanceWrites{Device: r.dev, r: r}
	r.dev = w
	q := p.Billboards[0]
	q.Spin = .5
	s.SetBillboard(0, q)
	s.SetParticleLook(0, gfx.ParticleLook{Params: mgl32.Vec4{.2, .3, .1, 0}})
	if _, err := r.RenderScene(s); err != nil || w.bytes != instanceStride || w.offset != 320*instanceStride {
		t.Fatal(err, w.bytes, w.offset)
	}
	w.fail = gfx.ErrUnsupported
	q.Seed = 7
	s.SetBillboard(0, q)
	if _, err := r.RenderScene(s); err == nil || r.instValid != 0 {
		t.Fatal("failed particle write left a live mirror", err, r.instValid)
	}
	w.fail = nil
	if _, err := r.RenderScene(s); err != nil {
		t.Fatal(err)
	}
	matchSceneRepack(t, r, s)
}
