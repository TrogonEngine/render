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
