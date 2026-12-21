package render

import (
	"bytes"
	"slices"
	"testing"

	"github.com/go-gl/mathgl/mgl32"
	"github.com/trogonengine/core/contracts/gfx"
	"github.com/trogonengine/render/dynamicgi/windfield"
	"github.com/trogonengine/render/null"
)

func TestRayDeltaDeformation(t *testing.T) {
	for _, mode := range []string{"portable", "native", "vertex-storage"} {
		t.Run(mode, func(t *testing.T) {
			r, dev := newRenderer(t, null.Config{}, Config{HardwareRayQueries: mode != "portable", AntiAliasing: AATemporal, GPUInstances: true})
			defer closeAll(t, r, dev)
			cache := &rayCacheTestDevice{Device: dev}
			switch mode {
			case "native":
				r.dev = cache
			case "vertex-storage":
				r.dev = &rayPlaybackDevice{rayCacheTestDevice: cache, scene: &r.rt}
			}
			rest, err := r.CreateMesh(cube())
			if err != nil {
				t.Fatal(err)
			}
			m := cube()
			m.Skin = make([]gfx.Influence, 3)
			for i := range m.Skin {
				m.Skin[i].Weights[0] = 1
			}
			m.Morphs = []gfx.MorphTarget{{Vertices: []uint32{0, 1, 2}, Position: [][3]float32{{0, 0, 1}, {0, 0, 1}, {0, 0, 1}}}}
			mesh, err := r.CreateMesh(m)
			if err != nil {
				t.Fatal(err)
			}
			p := packet([]gfx.MeshID{rest}, 2048)
			p.Environment.RayTracing = true
			for i := range 16 {
				pal, joints := p.AddPalette(1)
				joints[0] = mgl32.Ident4()
				morphs := p.AddMorphs([]float32{.25})
				for _, index := range []int{i, i + 256} {
					in := &p.Instances[index]
					in.Mesh = mesh
					in.Palette = pal
					in.Morphs = morphs
					in.MotionID = uint64(index + 1)
				}
			}
			settle(t, r, p)
			scene := NewScene(p)
			draw := func(want int) {
				t.Helper()
				if drew, err := r.RenderScene(scene); err != nil || !drew || r.RayInstancesVisited() != want {
					t.Fatalf("drew=%t err=%v visited=%d want=%d stats=%+v", drew, err, r.RayInstancesVisited(), want, r.SceneStats())
				}
			}
			draw(2048)
			scene.SetJoint(3, mgl32.Translate3D(.1, 0, 0))
			scene.SetMorph(7, gfx.MorphWeight{Weight: .5})
			draw(4)
			if mode != "portable" && r.RayBuildStats().Refit != 2 {
				t.Fatal(r.RayBuildStats())
			}
			if r.spheres[3][3] != r.spheres[259][3] {
				t.Fatal("shared pose bounds diverged")
			}
			p.Views[0].View[12]++
			scene.UpdateFrame(p)
			draw(0)
			if mode != "portable" && !r.RayBuildStats().SceneReused {
				t.Fatal(r.RayBuildStats())
			}
			in := scene.Instance(259)
			in.Transform[12] += .02
			scene.SetInstance(259, in)
			draw(1)
			if mode != "portable" && r.RayBuildStats().Reused != 17 {
				t.Fatal(r.RayBuildStats())
			}
			triangles, nodes := bytes.Clone(r.rt.poses.tris), bytes.Clone(r.rt.poses.nodes)
			records, bounds := bytes.Clone(r.rt.instanceData), slices.Clone(r.spheres)
			placements := slices.Clone(r.rt.native.instances)
			r.rt.poses.valid = 0
			if err := r.Render(&scene.packet); err != nil {
				t.Fatal(err)
			}
			if !bytes.Equal(triangles, r.rt.poses.tris) || !bytes.Equal(nodes, r.rt.poses.nodes) || !bytes.Equal(records, r.rt.instanceData) || !slices.Equal(bounds, r.spheres) || !slices.Equal(placements, r.rt.native.instances) {
				t.Fatalf("incremental data differ: triangles=%t bottom=%t instances=%t spheres=%t native=%t", bytes.Equal(triangles, r.rt.poses.tris), bytes.Equal(nodes, r.rt.poses.nodes), bytes.Equal(records, r.rt.instanceData), slices.Equal(bounds, r.spheres), slices.Equal(placements, r.rt.native.instances))
			}
		})
	}
}

func TestRayDeltaWind(t *testing.T) {
	for _, mode := range []string{"portable", "native", "vertex-storage"} {
		t.Run(mode, func(t *testing.T) {
			r, dev := newRenderer(t, null.Config{}, Config{HardwareRayQueries: mode != "portable", GPUInstances: true})
			defer closeAll(t, r, dev)
			cache := &rayCacheTestDevice{Device: dev}
			if mode == "native" {
				r.dev = cache
			}
			if mode == "vertex-storage" {
				r.dev = &rayPlaybackDevice{rayCacheTestDevice: cache, scene: &r.rt}
			}
			mesh, err := r.CreateMesh(cube())
			if err != nil {
				t.Fatal(err)
			}
			bend := gfx.WindBend{Sway: .1, Bend: .4}
			mat, err := r.CreateMaterial(&gfx.MaterialDesc{Wind: bend})
			if err != nil {
				t.Fatal(err)
			}
			p := packet([]gfx.MeshID{mesh}, 128)
			p.Environment.RayTracing = true
			p.Instances[3].Material = mat
			p.Instances[7].Material = mat
			settle(t, r, p)
			scene := NewScene(p)
			draw := func(n int) {
				t.Helper()
				p.Frame++
				p.Views[0].View[12] += .01
				scene.UpdateFrame(p)
				if _, err := r.RenderScene(scene); err != nil {
					t.Fatal(err)
				}
				if !r.rt.on || r.RayInstancesVisited() != n || len(r.rt.poses.cache) != 2 {
					t.Fatalf("on=%v, visited=%d want=%d, poses=%d", r.rt.on, r.RayInstancesVisited(), n, len(r.rt.poses.cache))
				}
				if mode == "vertex-storage" {
					if !r.rt.gpu.enabled || r.rt.gpu.failed {
						t.Fatal("wind lost GPU deformation")
					}
					return
				}
				for key, g := range r.rt.poses.cache {
					i := int(key.wind) - 1
					model := scene.Instance(i).Transform
					world := model.Mul4x1(mgl32.Vec4{0, 1, 0, 1}).Vec3()
					want := windfield.Position(p.Environment.Wind, bend, world, 1, 0)
					offset := uint64(g.triOff)*rayTriangleSize - r.rt.staticTris
					got := model.Mul4x1(rayPosition(r.rt.poses.tris[offset+32:]).Vec4(1)).Vec3()
					if !got.ApproxEqualThreshold(want, 1e-5) {
						t.Fatalf("instance %d got %v want %v", i, got, want)
					}
				}
			}
			draw(128)
			p.Environment.Wind = gfx.Wind{Velocity: mgl32.Vec2{4, 1}, Gust: .5}
			draw(2)
			draw(0)
			in := scene.Instance(3)
			in.Transform = mgl32.Translate3D(3, 0, -1).Mul4(mgl32.Scale3D(2, 2, 2))
			scene.SetInstance(3, in)
			p.Environment.Wind.Seconds = .7
			draw(2)
			in.Transform = mgl32.Translate3D(3, 0, -3)
			scene.SetInstance(3, in)
			draw(1)
			p.Environment.Wind = gfx.Wind{}
			draw(2)
		})
	}
}
