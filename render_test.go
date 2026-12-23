package render

import (
	"bytes"
	"errors"
	"fmt"
	"log/slog"
	"maps"
	"math/rand/v2"
	"strings"
	"testing"
	"time"

	"github.com/go-gl/mathgl/mgl32"

	"github.com/trogonengine/core"
	"github.com/trogonengine/core/contracts/gfx"
	"github.com/trogonengine/render/null"
)

func quietLogger() *slog.Logger { return slog.New(slog.NewTextHandler(new(bytes.Buffer), nil)) }

func cube() *gfx.MeshData {
	// One triangle is enough for the null device; the renderer does not
	// look at the geometry.
	return &gfx.MeshData{Label: "tri", Vertices: []float32{
		0, 0, 0, 0, 0, 1,
		1, 0, 0, 0, 0, 1,
		0, 1, 0, 0, 0, 1,
	}, Indices: []uint32{0, 1, 2}}
}

func packet(meshes []gfx.MeshID, n int) *gfx.FramePacket {
	p := &gfx.FramePacket{
		Views: []gfx.View{{Width: 64, Height: 32, View: mgl32.Ident4(),
			Proj: gfx.PerspectiveReverseZ(1, 2, 0.1)}},
		Sun: gfx.DirectionalLight{Direction: mgl32.Vec3{0, -1, 0}, Color: mgl32.Vec3{1, 1, 1}, Ambient: 0.1},
	}
	for i := range n {
		p.Instances = append(p.Instances, gfx.Instance{Mesh: meshes[i%len(meshes)],
			Transform: mgl32.Translate3D(float32(i), 0, 0), Color: mgl32.Vec4{1, 1, 1, 1}})
	}
	return p
}

// newRenderer makes a renderer on a null device. Its built-in pipelines
// are not queued for the background builder: the tests count device
// objects and pipeline builds, and say when the pipelines are built
// (PrewarmBuiltins, or inside the first frame). TestBuiltinsBuildInBackground
// covers the default.
func newRenderer(t testing.TB, dcfg null.Config, cfg Config) (*Renderer, *null.Device) {
	t.Helper()
	dev := null.New(dcfg)
	if cfg.Logger == nil {
		cfg.Logger = quietLogger()
	}
	cfg.NoBackgroundPrewarm = true
	r, err := New(dev, cfg)
	if err != nil {
		t.Fatal(err)
	}
	return r, dev
}

func closeAll(t testing.TB, r *Renderer, dev *null.Device) {
	t.Helper()
	if err := r.Close(); err != nil {
		t.Errorf("renderer Close: %v", err)
	}
	if err := dev.Close(); err != nil {
		t.Errorf("device Close: %v", err) // fails on leaked handles
	}
}

func TestRenderBatchesByMesh(t *testing.T) {
	r, dev := newRenderer(t, null.Config{}, Config{})
	a, err := r.CreateMesh(cube())
	if err != nil {
		t.Fatal(err)
	}
	b, _ := r.CreateMesh(cube())
	if err := r.PrewarmBuiltins(); err != nil {
		t.Fatal(err)
	}
	p := packet([]gfx.MeshID{a, b}, 10)
	p.Views[0].View = mgl32.Translate3D(-4.5, 0, -12) // every cube in view
	if err := r.Render(p); err != nil {
		t.Fatal(err)
	}
	// The depth prepass and the opaque pass each draw one batch per mesh.
	l := dev.LastSubmit()
	pass, perPass := -1, map[string]int{}
	for _, c := range l.Cmds {
		switch c.Op {
		case gfx.OpBeginPass:
			pass++
		case gfx.OpDrawIndexed:
			d := l.Passes[pass]
			target := dev.Label(d.Color.Target.Resource())
			if d.Color.Target == 0 {
				target = dev.Label(d.Depth.Target.Resource())
			}
			perPass[target]++
			if c.Instances != 5 || c.Count != 3 {
				t.Errorf("draw %+v, want 5 instances of 3 indices", c)
			}
		}
	}
	if perPass["view0.depth"] != 2 || perPass["view0.hdr"] != 2 || len(perPass) != 2 {
		t.Fatalf("indexed draws per target %v, want 2 in the prepass and 2 in the opaque pass", perPass)
	}
	for _, d := range l.Passes {
		if dev.Label(d.Depth.Target.Resource()) == "view0.depth" && d.Depth.Load == gfx.LoadClear && d.Depth.Clear != 0 {
			t.Errorf("view depth cleared to %v, want reverse-Z 0", d.Depth.Clear)
		}
	}
	s := r.Stats()
	if s.Frames != 1 || s.Instances < 20 || s.Pipelines.InFrame != 0 || s.SkippedDraws != 0 {
		t.Errorf("stats = %+v", s)
	}
	closeAll(t, r, dev)
}

type namedPass struct {
	name string
	log  *[]string
	err  error
}

func (p namedPass) Name() string { return p.name }
func (p namedPass) Encode(ctx *gfx.PassContext) error {
	*p.log = append(*p.log, p.name)
	return p.err
}

func TestPassOrder(t *testing.T) {
	r, dev := newRenderer(t, null.Config{}, Config{NoOpaquePass: true})
	var ran []string
	for _, e := range []struct {
		o gfx.PassOrder
		n string
	}{
		{gfx.PassUI, "ui"}, {gfx.PassShadow, "shadow"}, {gfx.PassPost, "post"},
		{gfx.PassOpaque, "opaque-a"}, {gfx.PassOpaque, "opaque-b"}, {gfx.PassSky, "sky"},
	} {
		if err := r.RegisterPass(e.o, namedPass{e.n, &ran, nil}); err != nil {
			t.Fatal(err)
		}
	}
	want := "shadow opaque-a opaque-b sky post ui"
	if got := strings.Join(r.PassNames(), " "); got != want {
		t.Fatalf("PassNames = %q, want %q", got, want)
	}
	p := packet([]gfx.MeshID{1}, 0)
	p.Views = append(p.Views, p.Views[0]) // two views: every pass runs per view
	if err := r.Render(p); err != nil {
		t.Fatal(err)
	}
	if got := strings.Join(ran, " "); got != want+" "+want {
		t.Fatalf("ran %q", got)
	}
	// One render pass per pass and view; only the first of each view clears.
	l := dev.LastSubmit()
	if len(l.Passes) != 12 {
		t.Fatalf("%d render passes, want 12", len(l.Passes))
	}
	for i, ps := range l.Passes {
		wantLoad := gfx.LoadKeep
		if i%6 == 0 {
			wantLoad = gfx.LoadClear
		}
		if ps.Color.Load != wantLoad || ps.Depth.Load != wantLoad {
			t.Errorf("pass %d load = %v/%v, want %v", i, ps.Color.Load, ps.Depth.Load, wantLoad)
		}
	}
	// A failing pass fails the frame with its name.
	boom := errors.New("boom")
	_ = r.RegisterPass(gfx.PassOverlay, namedPass{"bad", &ran, boom})
	if err := r.Render(p); !errors.Is(err, boom) || !strings.Contains(err.Error(), `"bad"`) {
		t.Fatalf("Render = %v", err)
	}
	closeAll(t, r, dev)
}

func TestPipelineCache(t *testing.T) {
	var logs bytes.Buffer
	r, dev := newRenderer(t, null.Config{}, Config{
		Logger: slog.New(slog.NewTextHandler(&logs, nil)), MaxVariants: 2,
	})
	pc := r.Pipelines()
	key := LitKey(gfx.FormatRGBA8Unorm, 0)

	if _, ok := pc.Lookup(key); ok {
		t.Fatal("empty cache hit")
	}
	if err := pc.Prewarm(key); err != nil {
		t.Fatal(err)
	}
	id, ok := pc.Lookup(key)
	if !ok || id == 0 {
		t.Fatal("prewarmed pipeline missing")
	}
	if id2, err := pc.Get(key); err != nil || id2 != id {
		t.Fatalf("Get = %v, %v; want %v", id2, err, id)
	}
	s := pc.Stats()
	if s.Pipelines != 1 || s.Prewarmed != 1 || s.Hits != 2 || s.Misses != 1 || s.InFrame != 0 {
		t.Fatalf("after prewarm: %+v", s)
	}

	// Background build through Request.
	unlit := LitKey(gfx.FormatRGBA8Unorm, LitUnlit)
	pc.Request(unlit, key)
	waitSettled(t, pc)
	if _, ok := pc.Lookup(unlit); !ok {
		t.Fatal("requested pipeline not built")
	}
	if s := pc.Stats(); s.Background != 1 || s.Pipelines != 2 {
		t.Fatalf("after request: %+v", s)
	}

	// A miss inside a frame compiles there, is counted and logged. The
	// opaque pass uses a key for another colour format here.
	r2, dev2 := newRenderer(t, null.Config{}, Config{
		Logger: slog.New(slog.NewTextHandler(&logs, nil)), ColorFormat: gfx.FormatBGRA8Unorm,
	})
	m, _ := r2.CreateMesh(cube())
	if err := r2.Render(packet([]gfx.MeshID{m}, 3)); err != nil {
		t.Fatal(err)
	}
	inFrame := r2.Pipelines().Stats().InFrame
	if inFrame == 0 {
		t.Fatal("no in-frame compile counted")
	}
	if !strings.Contains(logs.String(), "pipeline compiled inside a frame") {
		t.Error("in-frame compile was not logged")
	}
	if err := r2.Render(packet([]gfx.MeshID{m}, 3)); err != nil {
		t.Fatal(err)
	}
	if s := r2.Pipelines().Stats(); s.InFrame != inFrame {
		t.Fatalf("second frame compiled again: %+v", s)
	}
	closeAll(t, r2, dev2)

	// The variant cap: two feature masks exist; a third key with other
	// pipeline state reuses a module and is fine, a third mask is not.
	if err := pc.Prewarm(LitKey(gfx.FormatBGRA8Unorm, LitUnlit)); err != nil {
		t.Fatalf("same variant, other format: %v", err)
	}
	if _, err := pc.Get(LitKey(gfx.FormatRGBA8Unorm, 1<<len(litFeatures()))); err == nil {
		t.Fatal("undefined feature bit accepted")
	}
	if _, err := pc.Get(gfx.PipelineKey{Shader: "missing"}); !errors.Is(err, gfx.ErrUnknownShader) {
		t.Fatalf("unknown shader: %v", err)
	}
	if err := r.RegisterShader(&gfx.ShaderProgram{Name: "many", WGSL: "x", Features: []string{"A", "B"}}); err != nil {
		t.Fatal(err)
	}
	for f := uint32(0); f < 2; f++ {
		if _, err := pc.Get(gfx.PipelineKey{Shader: "many", Features: f}); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := pc.Get(gfx.PipelineKey{Shader: "many", Features: 2}); !errors.Is(err, gfx.ErrTooManyVariants) {
		t.Fatalf("third variant: %v", err)
	}
	closeAll(t, r, dev)
}

func waitSettled(t testing.TB, pc gfx.PipelineCache) {
	t.Helper()
	deadline := time.Now().Add(10 * time.Second)
	for !pc.Settled() {
		if time.Now().After(deadline) {
			t.Fatal("pipeline cache did not settle")
		}
		time.Sleep(time.Millisecond)
	}
}

// Deferred deletion with a simulated GPU two frames behind: a destroyed
// mesh stays alive until the frames that drew it have finished.
func TestDeferredDeletionWaitsForGPU(t *testing.T) {
	r, dev := newRenderer(t, null.Config{Lag: 2}, Config{FramesInFlight: 3})
	a, _ := r.CreateMesh(cube())
	b, _ := r.CreateMesh(cube())
	_ = r.PrewarmBuiltins()
	p := packet([]gfx.MeshID{a, b}, 4)

	if err := r.Render(p); err != nil { // submission 1 draws a and b
		t.Fatal(err)
	}
	buffers := dev.Counts().Live[gfx.KindBuffer]
	if err := r.DestroyMesh(a); err != nil {
		t.Fatal(err)
	}
	if r.Stats().DeferredPending != 2 {
		t.Fatalf("pending = %d, want 2", r.Stats().DeferredPending)
	}
	// Frames 2 and 3 do not draw a. Before each frame the renderer frees
	// what has completed: with Lag 2, submission 1 completes once 3 exist.
	p2 := packet([]gfx.MeshID{b}, 2)
	for frame := 2; frame <= 3; frame++ {
		if err := r.Render(p2); err != nil {
			t.Fatal(err)
		}
		if got := dev.Counts().Live[gfx.KindBuffer]; got != buffers {
			t.Fatalf("frame %d: mesh freed while submission 1 may still read it", frame)
		}
	}
	if err := r.Render(p2); err != nil { // frame 4 collects submission 1
		t.Fatal(err)
	}
	if got := dev.Counts().Live[gfx.KindBuffer]; got != buffers-2 {
		t.Fatalf("live buffers = %d, want %d", got, buffers-2)
	}
	if s := r.Stats(); s.DeferredFreed != 2 || s.DeferredPending != 0 {
		t.Fatalf("stats = %+v", s)
	}
	// The stale mesh in a packet is skipped, not drawn.
	if err := r.Render(p); err != nil {
		t.Fatal(err)
	}
	closeAll(t, r, dev)
}

// FramesInFlight bounds how far the CPU runs ahead of the simulated GPU.
func TestFramesInFlightThrottle(t *testing.T) {
	r, dev := newRenderer(t, null.Config{Lag: 100}, Config{FramesInFlight: 2})
	for range 10 {
		if err := r.Render(packet([]gfx.MeshID{1}, 0)); err != nil {
			t.Fatal(err)
		}
		if p := dev.Counts().Pending; p > 2 {
			t.Fatalf("%d submissions pending, want at most 2", p)
		}
	}
	closeAll(t, r, dev)
}

func TestResizeReplacesTargets(t *testing.T) {
	r, dev := newRenderer(t, null.Config{}, Config{})
	shared := dev.Counts().Live[gfx.KindTexture]
	p := packet([]gfx.MeshID{1}, 0)
	for _, w := range []uint32{64, 128, 128, 32} {
		p.Views[0].Width = w
		if err := r.Render(p); err != nil {
			t.Fatal(err)
		}
		// A view has 4 targets (output, HDR, depth and AO) and up to 6
		// bloom levels; the old set is deferred, so two sets at most.
		if got := dev.Counts().Live[gfx.KindTexture] - shared; got > 2*(4+6) {
			t.Fatalf("%d view textures alive after resize, want at most %d (old set deferred)", got, 2*(4+6))
		}
	}
	dst := make([]byte, 32*32*4)
	if err := r.ReadView(0, dst); err != nil {
		t.Fatal(err)
	}
	if err := r.ReadView(0, dst[:5]); err == nil {
		t.Fatal("short buffer accepted")
	}
	closeAll(t, r, dev)
}

func TestPluginsOnApp(t *testing.T) {
	np := null.NewPlugin(null.Config{})
	rp := NewPlugin(Config{Logger: quietLogger()})
	app := core.NewApp(rp, np) // order is resolved by capability
	if err := app.Start(); err != nil {
		t.Fatal(err)
	}
	if got := strings.Join(app.Order(), " "); got != "render.null render" {
		t.Fatalf("order = %q", got)
	}
	rend := app.MustResource[gfx.Renderer]()
	m, err := rend.CreateMesh(cube())
	if err != nil {
		t.Fatal(err)
	}
	if err := rend.Render(packet([]gfx.MeshID{m}, 3)); err != nil {
		t.Fatal(err)
	}
	if err := app.Shutdown(); err != nil {
		t.Fatalf("Shutdown: %v", err) // the null plugin reports leaks here
	}
	if c := np.Device().Counts(); c.Live.Total() != 0 {
		t.Fatalf("leaked %s", c.Live)
	}
}

func TestRenderFrameAllocs(t *testing.T) {
	r, dev := newRenderer(t, null.Config{}, Config{})
	defer closeAll(t, r, dev)
	m, _ := r.CreateMesh(cube())
	m2, _ := r.CreateMesh(cube())
	_ = r.PrewarmBuiltins()
	p := packet([]gfx.MeshID{m, m2}, 500)
	_ = r.Render(p) // grow buffers
	if a := testing.AllocsPerRun(50, func() { _ = r.Render(p) }); a != 0 {
		t.Errorf("a steady-state frame on the null device allocates %v times", a)
	}
}

// BenchmarkRenderFrame measures the renderer's own per-frame cost and
// allocations (decision 0024) on the null device: 2,000 instances over 50
// meshes.
func BenchmarkRenderFrame(b *testing.B) {
	r, dev := newRenderer(b, null.Config{}, Config{})
	defer closeAll(b, r, dev)
	var meshes []gfx.MeshID
	for range 50 {
		m, _ := r.CreateMesh(cube())
		meshes = append(meshes, m)
	}
	_ = r.PrewarmBuiltins()
	p := packet(meshes, 2000)
	b.ReportAllocs()
	for b.Loop() {
		if err := r.Render(p); err != nil {
			b.Fatal(err)
		}
	}
}

// BenchmarkRenderFrameMixed is a frame of a scene in packet order rather
// than draw order: instances of 64 meshes (half with LODs) under 8
// materials, at random places in front of the camera, a quarter of them
// mirrored, on the null device. With mat=mesh each mesh has its own
// material, as a model's parts do; with mat=random every instance picks
// one, so nearly every instance is a batch of its own.
func BenchmarkRenderFrameMixed(b *testing.B) {
	for _, random := range []bool{false, true} {
		for _, n := range []int{500, 2000, 10000} {
			name := fmt.Sprintf("mat=mesh/instances=%d", n)
			if random {
				name = fmt.Sprintf("mat=random/instances=%d", n)
			}
			b.Run(name, func(b *testing.B) {
				r, dev := newRenderer(b, null.Config{}, Config{})
				defer closeAll(b, r, dev)
				var meshes []gfx.MeshID
				for i := range 64 {
					d := cube()
					if i%2 == 0 {
						d = lodMesh(false)
					}
					m, err := r.CreateMesh(d)
					if err != nil {
						b.Fatal(err)
					}
					meshes = append(meshes, m)
				}
				mats := []gfx.MaterialID{0}
				for range 7 {
					d := defaultMaterialDesc()
					m, err := r.CreateMaterial(&d)
					if err != nil {
						b.Fatal(err)
					}
					mats = append(mats, m)
				}
				_ = r.PrewarmBuiltins()
				rng := rand.New(rand.NewPCG(1, 2))
				p := packet(meshes, 0)
				for range n {
					t := mgl32.Translate3D(rng.Float32()*40-20, rng.Float32()*10-5, -rng.Float32()*150)
					if rng.IntN(4) == 0 {
						t = t.Mul4(mgl32.Scale3D(-1, 1, 1))
					}
					k := rng.IntN(len(meshes))
					mat := mats[k%len(mats)]
					if random {
						mat = mats[rng.IntN(len(mats))]
					}
					p.Instances = append(p.Instances, gfx.Instance{Mesh: meshes[k],
						Material: mat, Transform: t, Color: mgl32.Vec4{1, 1, 1, 1}})
				}
				b.ReportAllocs()
				for b.Loop() {
					if err := r.Render(p); err != nil {
						b.Fatal(err)
					}
				}
			})
		}
	}
}

// TestSubmeshDraws: each submesh is drawn as its own index range, batched
// apart from the others; an instance of a submesh the mesh does not have
// is not drawn, and CreateMesh rejects ranges outside the indices.
func TestSubmeshDraws(t *testing.T) {
	r, dev := newRenderer(t, null.Config{}, Config{})
	two := cube()
	two.Indices = []uint32{0, 1, 2, 2, 1, 0, 0, 2, 1}
	two.Submeshes = []gfx.IndexRange{{First: 0, Count: 6}, {First: 6, Count: 3}}
	m, err := r.CreateMesh(two)
	if err != nil {
		t.Fatal(err)
	}
	for _, bad := range [][]gfx.IndexRange{{{First: 6, Count: 6}}, {{First: 0, Count: 0}}, {{First: 0, Count: 4}}} {
		d := *two
		d.Submeshes = bad
		if id, err := r.CreateMesh(&d); err == nil {
			t.Errorf("submeshes %+v accepted", bad)
			_ = r.DestroyMesh(id)
		}
	}
	if err := r.PrewarmBuiltins(); err != nil {
		t.Fatal(err)
	}
	p := packet([]gfx.MeshID{m}, 5)
	p.Views[0].View = mgl32.Translate3D(-2, 0, -12) // every cube in view
	for i := range p.Instances {
		p.Instances[i].Submesh = uint32(i % 3) // 2 of submesh 0, 2 of 1, 1 of a submesh that does not exist
	}
	if err := r.Render(p); err != nil {
		t.Fatal(err)
	}
	l := dev.LastSubmit()
	got := map[[2]uint32]uint32{} // {first index, count} -> instances, opaque pass only
	pass := -1
	for _, c := range l.Cmds {
		switch c.Op {
		case gfx.OpBeginPass:
			pass++
		case gfx.OpDrawIndexed:
			if dev.Label(l.Passes[pass].Color.Target.Resource()) == "view0.hdr" {
				got[[2]uint32{c.First, c.Count}] += c.Instances
			}
		}
	}
	if want := map[[2]uint32]uint32{{0, 6}: 2, {6, 3}: 2}; !maps.Equal(got, want) {
		t.Errorf("opaque draws (first, count) -> instances %v, want %v", got, want)
	}
	if err := r.DestroyMesh(m); err != nil {
		t.Fatal(err)
	}
}

// A batch with no instance in the view's frustum is left out of the view's
// prepass and opaque pass, but still casts into a light's shadow map.
func TestBatchOutsideViewNotDrawn(t *testing.T) {
	r, dev := newRenderer(t, null.Config{}, Config{})
	a, err := r.CreateMesh(cube())
	if err != nil {
		t.Fatal(err)
	}
	b, _ := r.CreateMesh(cube())
	if err := r.PrewarmBuiltins(); err != nil {
		t.Fatal(err)
	}
	p := packet([]gfx.MeshID{a, b}, 4)
	p.Views[0].View = mgl32.Translate3D(-1, 0, -12)
	p.Lights = []gfx.Light{{Type: gfx.LightSpot, Position: mgl32.Vec3{2, 2, 8}, Direction: mgl32.Vec3{0, -1, 0},
		Color: mgl32.Vec3{1, 1, 1}, Intensity: 10, Range: 50, Outer: 1.5, Shadows: true}}
	for i := range p.Instances {
		if p.Instances[i].Mesh == b {
			p.Instances[i].Transform = mgl32.Translate3D(float32(i), 0, 20) // behind the camera
		}
	}
	if err := r.Render(p); err != nil {
		t.Fatal(err)
	}
	l := dev.LastSubmit()
	pass, perPass := -1, map[string]int{}
	for _, c := range l.Cmds {
		switch c.Op {
		case gfx.OpBeginPass:
			pass++
		case gfx.OpDrawIndexed:
			d := l.Passes[pass]
			target := dev.Label(d.Color.Target.Resource())
			if d.Color.Target == 0 {
				target = dev.Label(d.Depth.Target.Resource())
			}
			perPass[target]++
		}
	}
	if perPass["view0.depth"] != 1 || perPass["view0.hdr"] != 1 {
		t.Errorf("indexed draws per target %v, want 1 in the prepass and 1 in the opaque pass", perPass)
	}
	shadow := 0
	for target, n := range perPass {
		if target != "view0.depth" && target != "view0.hdr" {
			shadow += n
		}
	}
	if shadow < 2 {
		t.Errorf("indexed draws per target %v, want both meshes in the spot's shadow map", perPass)
	}
	closeAll(t, r, dev)
}
