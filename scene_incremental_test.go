package render

import (
	"bytes"
	"os"
	"testing"

	"github.com/go-gl/mathgl/mgl32"
	"github.com/trogonengine/core/contracts/gfx"
	"github.com/trogonengine/render/null"
	"github.com/trogonengine/render/testscene"
)

type revisionInput uint64

func (i *revisionInput) ViewRevision() uint64 { return uint64(*i) }

type revisionPass struct {
	namedPass
	revisionInput
}

func TestIncrementalPublication(t *testing.T) {
	r, d := newRenderer(t, null.Config{}, Config{RedrawOnChange: true, GPUInstances: true})
	defer closeAll(t, r, d)
	var log []string
	pass := &revisionPass{namedPass: namedPass{name: "revision", log: &log}}
	if err := r.RegisterPass(gfx.PassUI, pass); err != nil {
		t.Fatal(err)
	}
	p := scenePacket(t, r, 2048)
	var pk gfx.Packets
	publish := func(indices []int) {
		*pk.Back() = *p
		r.TrackInstanceChanges(&pk, indices)
		pk.Publish()
	}
	draw := func(want bool, compared int) {
		t.Helper()
		if r.NeedsFrame(&pk) != want || r.ReconciledInstances() != compared {
			t.Fatalf("want draw=%t compared=%d got %d", want, compared, r.ReconciledInstances())
		}
		q, _ := pk.Front()
		if drew, err := r.drawScene(r.publishedScene(&pk, q), q); err != nil || drew != want {
			t.Fatal(drew, err)
		}
	}
	publish(nil)
	draw(true, 0)
	publish(nil)
	draw(false, 0)
	p.Instances[145].Transform[12]++
	indices := []int{145}
	publish(indices)
	indices[0] = 0
	draw(true, 1)
	if r.SceneStats().Patched != 1 {
		t.Fatal(r.SceneStats())
	}
	pass.revisionInput++
	draw(true, 1)
	draw(false, 1)
	var image revisionInput
	remove := r.WatchViewInput(&image)
	draw(true, 1)
	image++
	draw(true, 1)
	remove()
	remove()
	draw(true, 1)
	image++
	draw(false, 1)
	p.Instances[29].Color[0]++
	publish([]int{-1})
	draw(true, 2048)
	p.Instances[1024].Color[2]++
	publish([]int{1024})
	publish(nil)
	draw(true, 2048)
	publish(nil)
	draw(false, 0)
	p.Sun.Ambient += .1
	publish(nil)
	draw(true, 0)
}

func TestVulkanSceneTail(t *testing.T) {
	if testing.Short() || os.Getenv("GOD3_GFX_BACKEND") != "vulkan" {
		t.Skip("set GOD3_GFX_BACKEND=vulkan")
	}
	s := newStage(t, 128, 128, Config{GPUInstances: true, GPUShadowCulling: true, GPUShadowInvalidation: true, AntiAliasing: AAOff, NoBackgroundPrewarm: true})
	p := s.p
	p.Sun = gfx.DirectionalLight{Direction: mgl32.Vec3{.1, -1, -.1}, Color: mgl32.Vec3{1, 1, 1}, Ambient: .3, Shadows: true}
	in := gfx.Instance{Mesh: s.mesh(testscene.CubeMesh()), Color: mgl32.Vec4{1, 1, 1, 1}, Transform: mgl32.Translate3D(80, 0, -5)}
	for range 320 {
		p.Instances = append(p.Instances, in)
	}
	empty := s.draw().Pix
	in.Transform[12] = 0
	p.Instances = append(p.Instances, in)
	full := s.draw().Pix
	if bytes.Equal(full, empty) {
		t.Fatal("missing reference cube")
	}
	p.Instances = p.Instances[:320]
	scene := NewScene(p)
	for i := range 7 {
		want := empty
		if i%2 == 1 {
			scene.Add(in)
			want = full
		} else if i > 0 {
			scene.Remove(320)
		}
		if drew, err := s.r.RenderScene(scene); err != nil || !drew {
			t.Fatal(drew, err)
		}
		if got := s.read().Pix; !bytes.Equal(got, want) {
			t.Fatalf("stale tail frame %d", i)
		}
		if i > 0 && (s.r.SceneStats().Prepared != 0 || s.r.GPUInstanceStats().Reused != 320 || s.r.GPUShadowStats().Candidates != uint32(scene.Len())) {
			t.Fatal(i, s.r.SceneStats(), s.r.GPUInstanceStats(), s.r.GPUShadowStats())
		}
	}
}

func BenchmarkScenePublication(b *testing.B) {
	for _, tracked := range []bool{false, true} {
		name := "compare"
		if tracked {
			name = "tracked"
		}
		b.Run(name, func(b *testing.B) {
			r, d := newRenderer(b, null.Config{}, Config{RedrawOnChange: true})
			defer closeAll(b, r, d)
			p := scenePacket(b, r, 100000)
			var pk gfx.Packets
			publish := func() {
				*pk.Back() = *p
				if tracked {
					r.TrackInstanceChanges(&pk, []int{12345})
				}
				pk.Publish()
				front, _ := pk.Front()
				r.publishedScene(&pk, front).commit()
			}
			publish()
			b.ReportAllocs()
			for b.Loop() {
				p.Instances[12345].Transform[12] = 1 - p.Instances[12345].Transform[12]
				publish()
			}
			b.ReportMetric(float64(r.ReconciledInstances()), "records/op")
		})
	}
}

func TestSceneTailWithMorphPrefix(t *testing.T) {
	r, d := newRenderer(t, null.Config{}, Config{GPUInstances: true})
	defer closeAll(t, r, d)
	if err := r.PrewarmBuiltins(); err != nil {
		t.Fatal(err)
	}
	face, err := r.CreateMesh(ball())
	if err != nil {
		t.Fatal(err)
	}
	prop, err := r.CreateMesh(cube())
	if err != nil {
		t.Fatal(err)
	}
	p := packet([]gfx.MeshID{prop}, 320)
	p.Instances[0].Mesh = face
	p.Instances[0].Morphs = p.AddMorphs([]float32{.5})
	s := NewScene(p)
	draw := func() {
		t.Helper()
		if drawn, err := r.RenderScene(s); err != nil || !drawn {
			t.Fatal(drawn, err)
		}
		if len(r.morphs.states) != s.Len() || r.morphs.state(0) == 0 || r.morphs.state(int32(s.Len()-1)) != 0 {
			t.Fatal("invalid mixed morph state")
		}
	}
	draw()
	s.Add(s.Instance(2))
	draw()
	if r.SceneStats().Patched != 1 {
		t.Fatal("tail was repacked", r.SceneStats())
	}
	s.Remove(s.Len() - 1)
	draw()
	if r.SceneStats().Prepared != 0 {
		t.Fatal(r.SceneStats())
	}
}

func TestSceneTailPatchRetry(t *testing.T) {
	r, d := newRenderer(t, null.Config{}, Config{GPUInstances: true})
	defer closeAll(t, r, d)
	p := scenePacket(t, r, 320)
	in := p.Instances[0]
	for i := range p.Instances {
		p.Instances[i].Mesh = in.Mesh
	}
	s := NewScene(p)
	if _, err := r.RenderScene(s); err != nil {
		t.Fatal(err)
	}
	w := &instanceWrites{Device: r.dev, r: r, fail: gfx.ErrUnsupported}
	r.dev = w
	s.Add(in)
	if _, err := r.RenderScene(s); err == nil {
		t.Fatal("expected failure")
	}
	w.fail = nil
	if _, err := r.RenderScene(s); err != nil || r.SceneStats().Prepared != 321 {
		t.Fatal("failed to rebuild", err, r.SceneStats())
	}
}

func TestSceneRemoveSwap(t *testing.T) {
	r, d := newRenderer(t, null.Config{}, Config{GPUInstances: true})
	defer closeAll(t, r, d)
	p := scenePacket(t, r, 321)
	for i := range p.Instances {
		p.Instances[i].Mesh = p.Instances[0].Mesh
		p.Instances[i].MotionID = uint64(i + 1)
	}
	last := p.Instances[320]
	s := NewScene(p)
	if _, err := r.RenderScene(s); err != nil {
		t.Fatal(err)
	}
	if s.RemoveSwap(5) != 320 || s.Len() != 320 || s.Instance(5) != last {
		t.Fatal("incorrect swapped object")
	}
	if _, err := r.RenderScene(s); err != nil || r.SceneStats() != (SceneStats{Patched: 1}) || r.GPUInstanceStats().Reused != 319 {
		t.Fatal(err, r.SceneStats(), r.GPUInstanceStats())
	}
}
