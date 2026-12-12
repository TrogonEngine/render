package render

import (
	"errors"
	"testing"
	"time"

	"github.com/go-gl/mathgl/mgl32"

	"github.com/trogonengine/core"
	"github.com/trogonengine/core/contracts/gfx"
	"github.com/trogonengine/render/null"
)

func TestSurfaceView(t *testing.T) {
	r, dev := newRenderer(t, null.Config{SurfaceWidth: 100, SurfaceHeight: 50}, Config{})
	m, _ := r.CreateMesh(cube())
	if err := r.PrewarmBuiltins(gfx.FormatBGRA8Unorm); err != nil {
		t.Fatal(err)
	}
	p := packet([]gfx.MeshID{m}, 3)
	p.Views[0].Target = gfx.TargetSurface
	if err := r.Render(p); err != nil {
		t.Fatal(err)
	}
	l := dev.LastSubmit()
	if got := dev.Label(l.Passes[len(l.Passes)-1].Color.Target.Resource()); got != "surface" {
		t.Fatalf("the view's tone mapping drew into %q, want the surface", got)
	}
	if s := r.Stats(); s.SurfaceFrames != 1 || s.Pipelines.InFrame != 0 {
		t.Fatalf("stats %+v", s)
	}
	if err := r.ReadView(0, make([]byte, 100*50*4)); !errors.Is(err, gfx.ErrUnsupported) {
		t.Fatalf("ReadView of a surface view = %v, want ErrUnsupported", err)
	}

	// Minimized: no image, the view is skipped and nothing is submitted.
	dev.SetSurfaceSize(0, 0)
	submits := dev.Stats().Submits
	if err := r.Render(p); err != nil {
		t.Fatal(err)
	}
	if s := r.Stats(); s.SkippedViews != 1 || dev.Stats().Submits != submits {
		t.Fatalf("a frame with no surface image: stats %+v, submits %d -> %d", s, submits, dev.Stats().Submits)
	}

	// Restored at a new size: the depth target follows the image.
	dev.SetSurfaceSize(200, 80)
	if err := r.Render(p); err != nil {
		t.Fatal(err)
	}
	if r.views[0].w != 200 || r.views[0].h != 80 || !r.views[0].surface {
		t.Fatalf("surface slot %+v after a resize", r.views[0])
	}
	// Back to an offscreen view in the same slot: the swapchain image is
	// not freed (the device owns it), the slot gets its own target.
	p.Views[0].Target = gfx.TargetOffscreen
	if err := r.Render(p); err != nil {
		t.Fatal(err)
	}
	closeAll(t, r, dev)
}

// movingScene is a stand-in for simulation state until plugins/world (M2):
// one object that moves 1 m along +X per tick, interpolated for drawing.
type movingScene struct {
	core.BasePlugin
	mesh  gfx.MeshID
	state gfx.Interpolated
	ticks int
}

func (*movingScene) ID() string                  { return "test.scene" }
func (*movingScene) Requires() []core.Capability { return []core.Capability{gfx.CapRenderer} }

func (s *movingScene) Build(app *core.App) error {
	s.state = gfx.NewInterpolated(gfx.IdentityPose())
	if err := app.AddSystem(core.FixedUpdate, core.System{Name: "test.move", Run: func(*core.SystemCtx) {
		next := s.state.Curr
		next.Position[0]++
		s.state.Step(next)
		s.ticks++
	}}); err != nil {
		return err
	}
	return app.AddSystem(core.PostUpdate, core.System{
		Name:      "test.extract",
		WritesRes: core.Types(core.T[*gfx.Packets]()),
		Before:    []string{SystemPublish},
		Run: func(ctx *core.SystemCtx) {
			back := ctx.MustResource[*gfx.Packets]().Back()
			back.Views = append(back.Views, gfx.View{Target: gfx.TargetSurface, View: mgl32.Ident4(),
				Proj: gfx.PerspectiveReverseZ(1, 2, 0.1)})
			back.Instances = append(back.Instances, gfx.Instance{Mesh: s.mesh,
				Transform: s.state.Blend(ctx.Time().Alpha), Color: mgl32.Vec4{1, 1, 1, 1}})
		},
	})
}

func (s *movingScene) Init(app *core.App) error {
	r := app.MustResource[gfx.Renderer]()
	var err error
	if s.mesh, err = r.CreateMesh(cube()); err != nil {
		return err
	}
	return r.(*Renderer).PrewarmBuiltins(gfx.FormatBGRA8Unorm)
}

// recordPass keeps the transform of the first instance it is asked to draw.
type recordPass struct {
	drawn *mgl32.Mat4
	n     *int
}

func (recordPass) Name() string { return "record" }
func (p recordPass) Encode(ctx *gfx.PassContext) error {
	if len(ctx.Packet.Instances) > 0 {
		*p.drawn = ctx.Packet.Instances[0].Transform
		*p.n++
	}
	return nil
}

func startScene(t testing.TB) (*core.App, *movingScene, *null.Plugin, *Plugin) {
	t.Helper()
	dev := null.NewPlugin(null.Config{SurfaceWidth: 64, SurfaceHeight: 32})
	rp := NewPlugin(Config{Logger: quietLogger(), NoBackgroundPrewarm: true})
	scene := &movingScene{}
	app := core.NewApp(dev, rp, scene)
	if err := app.Start(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := app.Shutdown(); err != nil {
			t.Errorf("Shutdown: %v", err)
		}
	})
	return app, scene, dev, rp
}

// The frame loop extracts a packet in PostUpdate, publishes it, and the
// Render stage draws it; the transform drawn is the blend of the previous
// and current tick's poses by the clock's alpha.
func TestExtractionDrawsTheBlend(t *testing.T) {
	app, scene, dev, rp := startScene(t)
	var drawn mgl32.Mat4
	var draws int
	if err := rp.Renderer().RegisterPass(gfx.PassOverlay, recordPass{&drawn, &draws}); err != nil {
		t.Fatal(err)
	}
	period := time.Second / time.Duration(core.DefaultTickRate)
	for i, dt := range []time.Duration{period * 3 / 2, period / 4, period / 2, period * 2} {
		if err := app.Frame(dt); err != nil {
			t.Fatal(err)
		}
		alpha := app.Clock().Alpha()
		prev, curr := scene.state.Prev.Position[0], scene.state.Curr.Position[0]
		want := prev + (curr-prev)*alpha
		if draws != i+1 {
			t.Fatalf("frame %d: %d draws", i, draws)
		}
		if got := drawn[12]; mgl32.Abs(got-want) > 1e-5 {
			t.Fatalf("frame %d: drew x = %v, want the blend %v of %v and %v at alpha %v", i, got, want, prev, curr, alpha)
		}
		front, _ := app.MustResource[*gfx.Packets]().Front()
		if front.Alpha != alpha || front.Tick != app.Clock().Tick() || front.Frame != app.Time().Frame {
			t.Fatalf("frame %d: packet stamped %d/%d/%v", i, front.Frame, front.Tick, front.Alpha)
		}
		t.Logf("frame %d: ticks %d, alpha %.2f, drawn x %.2f between %.0f and %.0f", i, scene.ticks, alpha, drawn[12], prev, curr)
	}
	if a := app.Clock().Alpha(); a == 0 || a == 1 {
		t.Fatalf("the test never drew a real blend (alpha %v)", a)
	}

	// While minimized the surface has no image: the frame still updates,
	// the view is skipped, and drawing resumes after the restore.
	dev.Device().SetSurfaceSize(0, 0)
	if err := app.Frame(period); err != nil {
		t.Fatal(err)
	}
	if draws != 4 || rp.Renderer().Stats().SkippedViews != 1 {
		t.Fatalf("minimized frame drew: draws %d, stats %+v", draws, rp.Renderer().Stats())
	}
	dev.Device().SetSurfaceSize(64, 32)
	if err := app.Frame(period); err != nil || draws != 5 {
		t.Fatalf("after restore: %v, draws %d", err, draws)
	}
	if rp.Failures() != 0 {
		t.Fatal(rp.Err())
	}
}

// The draw half reads the front packet, never the one extraction fills.
func TestPacketsDoubleBuffered(t *testing.T) {
	app, _, _, _ := startScene(t)
	pk := app.MustResource[*gfx.Packets]()
	if _, ok := pk.Front(); ok {
		t.Fatal("a packet is published before the first frame")
	}
	if err := app.FrameUpdate(time.Second / 60); err != nil {
		t.Fatal(err)
	}
	front, ok := pk.Front()
	if !ok || front == pk.Back() || len(front.Instances) != 1 || len(pk.Back().Instances) != 0 {
		t.Fatalf("after one update: front %p (%d instances), back %p (%d)", front, len(front.Instances), pk.Back(), len(pk.Back().Instances))
	}
}

// A renderer rebuild on the same device frees everything and the loop
// keeps drawing once the meshes are uploaded again.
func TestRendererRebuild(t *testing.T) {
	app, scene, dev, rp := startScene(t)
	if err := app.Frame(time.Second / 60); err != nil {
		t.Fatal(err)
	}
	if err := rp.Rebuild(app, nil); err != nil {
		t.Fatal(err)
	}
	// Only what a new renderer makes in New is alive.
	fresh := null.New(null.Config{})
	fr, err := New(fresh, Config{Logger: quietLogger(), NoBackgroundPrewarm: true})
	if err != nil {
		t.Fatal(err)
	}
	want := fresh.Stats().Live.Total()
	_ = fr.Close()
	if n := dev.Device().Stats().Live.Total(); n != want {
		t.Fatalf("%d objects alive after the rebuild, want the %d of a new renderer", n, want)
	}
	if err := scene.Init(app); err != nil { // upload again
		t.Fatal(err)
	}
	before := rp.Renderer().Stats().Frames
	if err := app.Frame(time.Second / 60); err != nil || rp.Renderer().Stats().Frames != before+1 {
		t.Fatalf("after the rebuild: %v, frames %d", err, rp.Renderer().Stats().Frames)
	}
}

// A steady-state frame of the whole loop (update half, extraction,
// publish, draw half, render on the null device) allocates nothing.
func TestLoopFrameAllocs(t *testing.T) {
	app, _, _, _ := startScene(t)
	for range 3 {
		_ = app.Frame(time.Second / 60) // grow buffers
	}
	if a := testing.AllocsPerRun(100, func() {
		if err := app.Frame(time.Second / 60); err != nil {
			t.Fatal(err)
		}
	}); a != 0 {
		t.Errorf("a steady-state frame allocates %v times", a)
	}
}

// TestZeroSizeViewIsSkipped: a view of zero width or height (a collapsed
// dock panel) is skipped, frees its old targets, and draws again at its
// new size; the other views of the packet are drawn as usual.
func TestZeroSizeViewIsSkipped(t *testing.T) {
	r, _ := newRenderer(t, null.Config{}, Config{})
	m, _ := r.CreateMesh(cube())
	p := packet([]gfx.MeshID{m}, 2)
	p.Views = append(p.Views, p.Views[0])
	if err := r.Render(p); err != nil {
		t.Fatal(err)
	}
	if err := r.ReadView(1, make([]byte, 64*32*4)); err != nil {
		t.Fatal(err)
	}
	for _, size := range [][2]uint32{{0, 32}, {64, 0}, {0, 0}} {
		p.Views[1].Width, p.Views[1].Height = size[0], size[1]
		before := r.Stats().SkippedViews
		if err := r.Render(p); err != nil {
			t.Fatalf("a %dx%d view: %v", size[0], size[1], err)
		}
		if got := r.Stats().SkippedViews - before; got != 1 {
			t.Fatalf("a %dx%d view: %d views skipped, want 1", size[0], size[1], got)
		}
		if err := r.ReadView(1, nil); err == nil {
			t.Fatal("ReadView of a skipped view returned no error")
		}
		if err := r.ReadView(0, make([]byte, 64*32*4)); err != nil {
			t.Fatalf("the other view: %v", err)
		}
	}
	p.Views[1].Width, p.Views[1].Height = 16, 8
	if err := r.Render(p); err != nil {
		t.Fatal(err)
	}
	if err := r.ReadView(1, make([]byte, 16*8*4)); err != nil {
		t.Fatalf("the view expanded again: %v", err)
	}
}

// TestMirroredInstances: an instance whose transform mirrors (a negative
// determinant) reverses its triangles' winding, so it is batched apart and
// drawn with front faces culled; two mirrors make a rotation and draw as
// usual.
func TestMirroredInstances(t *testing.T) {
	r, dev := newRenderer(t, null.Config{}, Config{})
	m, _ := r.CreateMesh(cube())
	p := packet([]gfx.MeshID{m}, 0)
	p.Instances = []gfx.Instance{
		{Mesh: m, Transform: mgl32.Translate3D(0, 0, -5), Color: mgl32.Vec4{1, 1, 1, 1}},
		{Mesh: m, Transform: mgl32.Translate3D(2, 0, -5).Mul4(mgl32.Scale3D(-1, 1, 1)), Color: mgl32.Vec4{1, 1, 1, 1}},
		{Mesh: m, Transform: mgl32.Translate3D(-2, 0, -5).Mul4(mgl32.Scale3D(-1, -1, 1)), Color: mgl32.Vec4{1, 1, 1, 1}},
	}
	if k := mirrorKey(r.defMat.lit); k.Cull != gfx.CullFront || mirrorKey(k) != r.defMat.lit {
		t.Fatalf("mirrorKey of the lit key: cull %v", k.Cull)
	}
	if err := r.PrewarmBuiltins(); err != nil {
		t.Fatal(err)
	}
	if err := r.Render(p); err != nil {
		t.Fatal(err)
	}
	var mirrored, plain uint32
	for _, b := range r.batches {
		if b.mirrored {
			mirrored += b.count
		} else {
			plain += b.count
		}
	}
	if mirrored != 1 || plain != 2 {
		t.Fatalf("%d mirrored and %d plain instances batched, want 1 and 2", mirrored, plain)
	}
	// The mirrored pipelines are built in the background; once they are,
	// the next frame draws everything with them.
	waitSettled(t, r.Pipelines())
	skipped := r.Stats().SkippedDraws
	if err := r.Render(p); err != nil {
		t.Fatal(err)
	}
	if got := r.Stats().SkippedDraws - skipped; got != 0 {
		t.Errorf("%d draws skipped once the mirrored pipelines were built", got)
	}
	want, st := r.cache.state(mirrorKey(r.defMat.lit))
	if st != pipeReady {
		t.Fatalf("mirrored lit pipeline state %v", st)
	}
	found := false
	for _, c := range dev.LastSubmit().Cmds {
		if c.Op == gfx.OpSetPipeline && c.ID == uint64(want) {
			found = true
		}
	}
	if !found {
		t.Error("the frame never bound the mirrored lit pipeline")
	}
}

// TestInputToPacketFrames runs a null driver faster than the fixed tick.
// Only the first draw containing the consuming tick may report the press.
func TestInputToPacketFrames(t *testing.T) {
	app, _, _, _ := startScene(t)
	packets := app.MustResource[*gfx.Packets]()
	at := time.Unix(100, 0)
	in := app.Input()
	in.PushAt(core.InputEvent{Kind: core.InputPress, Code: 4}, at)
	for frame := 1; frame <= 3; frame++ {
		if err := app.FrameUpdate(10 * time.Millisecond); err != nil {
			t.Fatal(err)
		}
		if err := app.FrameDraw(); err != nil {
			t.Fatal(err)
		}
		packet, ok := packets.Front()
		if !ok {
			t.Fatal("missing packet")
		}
		stamp := in.TakeStamp(packet.Tick)
		if frame == 2 {

			if packet.Tick != 1 || !in.Snapshot().Pressed(core.DeviceKeyboard, 4) || stamp.Tick != packet.Tick || stamp.At != at {
				t.Fatal(packet, stamp)
			}
		} else if !stamp.At.IsZero() {
			t.Fatal(frame, stamp)
		}
	}
	// No draw between consuming ticks. Keep the oldest accepted arrival.
	in.SetAccepted(core.Sources(core.SourceAgent))
	in.PushAt(core.InputEvent{Kind: core.InputPress, Code: 5}, at)
	for i := 1; i <= 2; i++ {
		for j := range 2 {
			in.PushAt(core.InputEvent{Kind: core.InputMotion, Source: core.SourceAgent, X: 1}, at.Add(time.Duration(i*10+j)*time.Millisecond))
		}
		if err := app.FrameUpdate(17 * time.Millisecond); err != nil {
			t.Fatal(err)
		}
	}
	if got := in.TakeStamp(1); !got.At.IsZero() {
		t.Fatal("old packet consumed a later event", got)
	}
	if got := in.TakeStamp(app.Time().Tick); got.Tick != 2 || got.At != at.Add(10*time.Millisecond) {
		t.Fatal(got)
	}
}
