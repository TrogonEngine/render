package render

import (
	"bytes"
	"os"
	"testing"

	"github.com/go-gl/mathgl/mgl32"
	"github.com/trogonengine/core/contracts/gfx"
	"github.com/trogonengine/render/null"
)

func TestSceneRetainedMotion(t *testing.T) {
	r, d := newRenderer(t, null.Config{}, Config{AntiAliasing: AATemporal})
	defer closeAll(t, r, d)
	p := scenePacket(t, r, 1024)
	p.Instances[63].MotionID = 17
	s := NewScene(p)
	draw := func(count int) {
		t.Helper()
		if drew, err := r.RenderScene(s); err != nil || !drew {
			t.Fatal(drew, err)
		}
		if len(r.motion.data) != count*motionStride || len(r.motion.last) != count {
			t.Fatal(len(r.motion.last), len(r.motion.data))
		}
	}
	draw(1)
	in := s.Instance(63)
	prev := in.Transform
	in.Transform[12]++
	s.SetInstance(63, in)
	draw(1)
	if r.SceneStats() != (SceneStats{Patched: 1}) || !bytes.Equal(r.motion.data[instanceStride:], uploadBytes(prev[:])) {
		t.Fatal("bad previous transform", r.SceneStats())
	}
	draw(1)
	if r.GPUInstanceStats().Reused != 1024 || !bytes.Equal(r.motion.data[instanceStride:], uploadBytes(in.Transform[:])) {
		t.Fatal("motion did not settle")
	}
	in.MotionID = 0
	s.SetInstance(63, in)
	draw(0)
	in = s.Instance(3)
	in.MotionID = 12
	s.SetInstance(3, in)
	draw(1)
	if r.motion.last[12].model != in.Transform || r.SceneStats().Prepared != 0 {
		t.Fatal("new motion tag missed")
	}
}

func TestScenePortableRayDeltas(t *testing.T) {
	r, d := newRenderer(t, null.Config{}, Config{})
	defer closeAll(t, r, d)
	w := &rayPlaybackDevice{rayCacheTestDevice: &rayCacheTestDevice{Device: d}, scene: &r.rt}
	r.dev = w
	p := scenePacket(t, r, 1024)
	p.Environment.RayTracing = true
	settle(t, r, p)
	s := NewScene(p)
	draw := func(n int) {
		t.Helper()
		if drew, err := r.RenderScene(s); err != nil || !drew || r.RayInstancesVisited() != n {
			t.Fatalf("drew=%t err=%v visited=%d expected=%d sparse=%t stats=%+v", drew, err, r.RayInstancesVisited(), n, r.rt.sparse, r.SceneStats())
		}
	}
	draw(1024)
	p.Views[0].View[12]++
	s.UpdateFrame(p)
	draw(0)
	in := s.Instance(71)
	in.Transform[12] += .05
	in.Color[1] = .125
	s.SetInstance(71, in)
	w.instances, w.top = 0, 0
	draw(1)
	if w.instances != gpuRtInstanceSize || w.top == 0 || w.top >= len(r.rt.tlasData) {
		t.Fatal(w.instances, w.top)
	}
	records, nodes := bytes.Clone(r.rt.instanceData), bytes.Clone(r.rt.tlasData)
	if err := r.Render(&s.packet); err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(records, r.rt.instanceData) || !bytes.Equal(nodes, r.rt.tlasData) {
		t.Fatal("sparse and ordinary ray data differ")
	}
	draw(1024)
	w.rejectTop = true
	in.Transform[12] += .1
	s.SetInstance(71, in)
	if _, err := r.RenderScene(s); err == nil {
		t.Fatal("missing upload failure")
	}
	w.rejectTop = false
	w.top = 0
	draw(1024)
	if w.top < len(nodes) {
		t.Fatal("missing recovery upload")
	}
}

func BenchmarkScenePortableRayEdit(b *testing.B) {
	r, d := newRenderer(b, null.Config{}, Config{})
	defer closeAll(b, r, d)
	p := scenePacket(b, r, 100000)
	p.Environment.RayTracing = true
	s := NewScene(p)
	for i := 0; i < 100; i++ {
		if _, err := r.RenderScene(s); err != nil {
			b.Fatal(err)
		}
		if r.rt.sparse {
			break
		}
		r.InvalidateViewCache()
	}
	if !r.rt.sparse {
		b.Fatal("no tree")
	}
	b.ReportAllocs()
	for b.Loop() {
		in := s.Instance(42)
		in.Transform[12] = 1 - in.Transform[12]
		s.SetInstance(42, in)
		if _, err := r.RenderScene(s); err != nil {
			b.Fatal(err)
		}
	}
	b.ReportMetric(float64(r.RayInstancesVisited()), "visited/op")
}

func TestVulkanSceneMotionHistory(t *testing.T) {
	if testing.Short() || os.Getenv("GOD3_GFX_BACKEND") != "vulkan" {
		t.Skip("requires Vulkan")
	}
	const w, h = 96, 64
	run := func(retain bool) [][]byte {
		s := newStage(t, w, h, Config{AntiAliasing: AATemporal, NoBackgroundPrewarm: true, GPUInstances: true})
		r, p := s.r, s.p
		p.Instances = []gfx.Instance{{Mesh: s.mesh(motionTriangle(false)), MotionID: 7, Transform: mgl32.Translate3D(-1, -.78, -2).Mul4(mgl32.Scale3D(2, 1.55, 1)), Color: mgl32.Vec4{1, 1, 1, 1}}}
		s.draw()
		scene := NewScene(p)
		var frames [][]byte
		for i, x := range []float32{-1, -.9, -.9, -1, -1} {
			p.Frame++
			p.Instances[0].Transform[12] = x
			if retain {
				scene.UpdateFrame(p)
				scene.SetInstance(0, p.Instances[0])
				if drew, err := r.RenderScene(scene); err != nil || !drew {
					t.Fatal(drew, err)
				}
				if i > 0 && r.SceneStats().Prepared != 0 {
					t.Fatal(r.SceneStats())
				}
			} else {
				if err := r.Render(p); err != nil {
					t.Fatal(err)
				}
			}
			frame := make([]byte, w*h*8)
			if err := r.dev.ReadTextureRegion(r.views[0].taa.velocity, w, h, frame); err != nil {
				t.Fatal(err)
			}
			frames = append(frames, frame)
		}
		return frames
	}
	got, want := run(true), run(false)
	if bytes.Equal(got[1], got[2]) {
		t.Fatal("missing movement")
	}
	for i := range got {
		if !bytes.Equal(got[i], want[i]) {
			t.Fatalf("velocity differs on frame %d", i)
		}
	}
}
