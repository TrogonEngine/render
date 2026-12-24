package render

import (
	"bytes"
	"errors"
	"image"
	"os"
	"testing"

	"github.com/go-gl/mathgl/mgl32"
	"github.com/trogonengine/core/contracts/gfx"
	"github.com/trogonengine/render/null"
	"github.com/trogonengine/render/testscene"
)

func scenePacket(t testing.TB, r *Renderer, n int) *gfx.FramePacket {
	t.Helper()
	if err := r.PrewarmBuiltins(); err != nil {
		t.Fatal(err)
	}
	a, err := r.CreateMesh(cube())
	if err != nil {
		t.Fatal(err)
	}
	b, err := r.CreateMesh(cube())
	if err != nil {
		t.Fatal(err)
	}
	p := packet([]gfx.MeshID{b, a}, n)
	for i := range p.Instances {
		p.Instances[i].Transform[14] = -10
	}
	return p
}

func TestSceneSparseEdit(t *testing.T) {
	r, d := newRenderer(t, null.Config{Lag: 2}, Config{GPUInstances: true, GPUShadowCulling: true, VirtualShadows: true})
	defer closeAll(t, r, d)
	p := scenePacket(t, r, 2048)
	p.Sun.Shadows = true
	s := NewScene(p)
	draw := func(want bool) {
		t.Helper()
		if ok, err := r.RenderScene(s); err != nil || ok != want {
			t.Fatalf("draw=%v err=%v want %v", ok, err, want)
		}
	}
	draw(true)
	draw(false)
	w := &instanceWrites{Device: r.dev, r: r}
	r.dev = w
	in := s.Instance(5)
	in.Transform[12] = 9
	s.SetInstance(5, in)
	in.Color[2] = .2
	s.SetInstance(5, in)
	draw(true)
	slot := r.scenes.slots[5]
	if w.bytes != instanceStride || w.offset != uint64(slot)*instanceStride || r.order[slot] != 5 || r.SceneStats() != (SceneStats{Patched: 1}) || r.GPUInstanceStats().Reused != 2047 {
		t.Fatalf("slot=%d writes=%d at %d stats=%+v %+v", slot, w.bytes, w.offset, r.SceneStats(), r.GPUInstanceStats())
	}
	for _, g := range []*gpuCasterStream{&r.gpuCasters, &r.resident.stream} {
		if g.active == 0 || !bytes.Equal(g.boundData[16*slot:16*slot+4], uploadBytes(r.spheres[5][:1])) || r.spheres[5][0] != 9.5 {
			t.Fatal("stale sphere")
		}
	}
	p.Views[0].View[12] = .5
	s.UpdateFrame(p)
	draw(true)
	if w.bytes != instanceStride || r.GPUInstanceStats().Reused != 2048 {
		t.Fatal("camera staged objects")
	}
	draw(false)
	// A mesh replacement is sorted into the retained draw runs.
	in.Mesh = s.Instance(6).Mesh
	s.SetInstance(5, in)
	draw(true)
	if r.SceneStats().Prepared != 1 || r.GPUInstanceStats().Reused != 2047 {
		t.Fatal(r.SceneStats())
	}
	s.Remove(s.Add(in))
	draw(true)
	if r.SceneStats().Prepared != 0 || r.GPUInstanceStats().Reused != 2048 {
		t.Fatal(r.SceneStats())
	}
	// A different rendering API can have an identical numeric revision.
	checkViewSubmit(t, r, p, 1, true)
	draw(true)
	if r.SceneStats().Prepared != 2048 {
		t.Fatal("reused unrelated packet")
	}
}

func TestScenePatchRetry(t *testing.T) {
	r, d := newRenderer(t, null.Config{}, Config{GPUInstances: true})
	defer closeAll(t, r, d)
	s := NewScene(scenePacket(t, r, 600))
	if _, err := r.RenderScene(s); err != nil {
		t.Fatal(err)
	}
	w := &instanceWrites{Device: r.dev, r: r, fail: gfx.ErrUnsupported}
	r.dev = w
	in := s.Instance(55)
	in.Transform[12] = 1
	s.SetInstance(55, in)
	if _, err := r.RenderScene(s); !errors.Is(err, w.fail) {
		t.Fatal(err)
	}
	w.fail = nil
	if _, err := r.RenderScene(s); err != nil || r.SceneStats().Prepared != 600 {
		t.Fatal(err, r.SceneStats())
	}
}

func TestSceneWindowScheduler(t *testing.T) {
	r, d := newRenderer(t, null.Config{SurfaceWidth: 64, SurfaceHeight: 32}, Config{RedrawOnChange: true})
	defer closeAll(t, r, d)
	p := scenePacket(t, r, 512)
	if err := r.PrewarmBuiltins(gfx.FormatBGRA8Unorm); err != nil {
		t.Fatal(err)
	}
	var pk gfx.Packets
	publish := func() {
		p.Tick++
		p.Revision++
		*pk.Back() = *p
		pk.Publish()
	}
	draw := func() {
		t.Helper()
		if !r.NeedsFrame(&pk) {
			t.Fatal("missed redraw")
		}
		q, _ := pk.Front()
		if drew, err := r.drawScene(r.publishedScene(&pk, q), q); err != nil || !drew {
			t.Fatal(drew, err)
		}
		if r.NeedsFrame(&pk) {
			t.Fatal("unnecessary presentation")
		}
	}
	for _, target := range []gfx.ViewTarget{gfx.TargetSurface, gfx.TargetPanel} {
		p.Views[0].Target = target
		publish()
		draw()
		before := d.Stats().Submits
		for range 6 {
			publish()
			if r.NeedsFrame(&pk) {
				t.Fatal("tick woke idle window")
			}
		}
		if d.Stats().Submits != before {
			t.Fatal("idle submission")
		}
		p.Instances[17].Transform[12]++
		publish()
		draw()
		if r.SceneStats().Patched != 1 {
			t.Fatal(r.SceneStats())
		}
		p.Views[0].View[12] += .125
		publish()
		draw()
		if r.GPUInstanceStats().Reused != 512 {
			t.Fatal("camera invalidated staging")
		}
		if err := r.SetSurfaceHUD(image.NewRGBA(image.Rect(0, 0, 8, 8)), 1); err != nil {
			t.Fatal(err)
		}
		draw()
		if err := r.SetSurfaceHUD(nil, 1); err != nil {
			t.Fatal(err)
		}
		draw()
		r.InvalidateViewCache()
		draw()
	}
}

func TestSceneLiveOptions(t *testing.T) {
	r, d := newRenderer(t, null.Config{Lag: 2}, Config{})
	defer closeAll(t, r, d)
	p := scenePacket(t, r, 1024)
	p.Sun.Shadows = true
	scene := NewScene(p)
	for _, o := range []SceneOptions{{}, {GPUInstances: true, GPUShadowCulling: true, GPUShadowInvalidation: true, VirtualShadows: true, GPUClusters: true, RedrawOnChange: true}, {AdaptiveInstances: true, GPUShadowCulling: true}, {}} {
		if err := r.SetSceneOptions(o); err != nil || o != r.SceneOptions() {
			t.Fatal(err, r.SceneOptions())
		}
		if drew, err := r.RenderScene(scene); err != nil || !drew {
			t.Fatal(drew, err)
		}
		if (r.resident.stream.active != 0) != o.GPUInstances || (r.gpuCasters.active != 0) != o.GPUShadowCulling {
			t.Fatal("stream not updated", o)
		}
	}
}

func TestVulkanSceneSparse(t *testing.T) {
	if testing.Short() || os.Getenv("GOD3_GFX_BACKEND") != "vulkan" {
		t.Skip("set GOD3_GFX_BACKEND=vulkan")
	}
	run := func(resident bool) [][]byte {
		stage := newStage(t, 160, 128, Config{GPUInstances: resident, GPUShadowCulling: resident, GPUShadowInvalidation: resident, NoShadowCache: !resident, AntiAliasing: AAOff, NoBackgroundPrewarm: true})
		p := stage.p
		p.Sun = gfx.DirectionalLight{Direction: mgl32.Vec3{.1, -1, -.1}, Color: mgl32.Vec3{1, 1, 1}, Ambient: .2, Shadows: true}
		id := stage.mesh(testscene.CubeMesh())
		for i := range 513 {
			p.Instances = append(p.Instances, gfx.Instance{Mesh: id, Color: mgl32.Vec4{1, .05, .08, 1}, Transform: mgl32.Translate3D(60+float32(i), 0, -5)})
		}
		_ = stage.draw()
		s := NewScene(p)
		var frames [][]byte
		for i, x := range []float32{60, 0, 1, 1, 60} {
			in := &p.Instances[0]
			in.Transform[12] = x
			if i == 3 {
				in.Color = mgl32.Vec4{.02, 1, .1, 1}
			}
			if resident {
				s.SetInstance(0, *in)
				if drew, err := stage.r.RenderScene(s); err != nil || !drew {
					t.Fatal(drew, err)
				}
				if i > 0 && stage.r.SceneStats().Patched != 1 {
					t.Fatal(stage.r.SceneStats())
				}
				frames = append(frames, stage.read().Pix)
			} else {
				frames = append(frames, stage.draw().Pix)
			}
		}
		return frames
	}
	got, ref := run(true), run(false)
	for i := range got {
		if !bytes.Equal(got[i], ref[i]) {
			t.Fatalf("frame %d differs from direct", i)
		}
		if i > 0 && bytes.Equal(got[i], got[i-1]) {
			t.Fatalf("frame %d failed to update", i)
		}
	}
}

func BenchmarkSceneOneEdit(b *testing.B) {
	r, d := newRenderer(b, null.Config{}, Config{GPUInstances: true})
	defer closeAll(b, r, d)
	s := NewScene(scenePacket(b, r, 100000))
	if _, err := r.RenderScene(s); err != nil {
		b.Fatal(err)
	}
	w := &instanceWrites{Device: r.dev, r: r}
	r.dev = w
	b.ReportAllocs()
	for b.Loop() {
		in := s.Instance(1)
		in.Transform[12] = 1.25 - in.Transform[12]
		s.SetInstance(1, in)
		if _, err := r.RenderScene(s); err != nil {
			b.Fatal(err)
		}
	}
	b.ReportMetric(float64(w.bytes)/float64(b.N), "instance-B/frame")
}
