package render

import (
	"errors"
	"sync/atomic"
	"testing"
	"time"

	"github.com/go-gl/mathgl/mgl32"

	"github.com/trogonengine/core"
	"github.com/trogonengine/core/contracts/gfx"
	"github.com/trogonengine/render/null"
)

var errInjected = errors.New("injected rebuild failure")

// flakyDevice is a null device whose renderer creation fails while fail
// is set (its first call, CreateBindGroupLayout, fails), and which counts
// device rebuilds.
type flakyDevice struct {
	*null.Device
	fail     atomic.Bool
	failed   atomic.Int32 // renderer creations that failed
	rebuilds atomic.Int32
}

func (d *flakyDevice) CreateBindGroupLayout(desc *gfx.BindGroupLayoutDesc) (gfx.BindGroupLayoutID, error) {
	if d.fail.Load() {
		d.failed.Add(1)
		return 0, errInjected
	}
	return d.Device.CreateBindGroupLayout(desc)
}

func (d *flakyDevice) Rebuild() error { d.rebuilds.Add(1); return nil }

// devicePlugin provides a given device, and a system that adds one
// offscreen view to every packet.
type devicePlugin struct {
	core.BasePlugin
	dev gfx.Device
}

func (*devicePlugin) ID() string                     { return "test.device" }
func (*devicePlugin) Provides() []core.Capability    { return []core.Capability{gfx.CapDevice} }
func (p *devicePlugin) Init(app *core.App) error     { app.SetResource[gfx.Device](p.dev); return nil }
func (p *devicePlugin) Shutdown(app *core.App) error { app.RemoveResource[gfx.Device](); return nil }
func (p *devicePlugin) Build(app *core.App) error {
	return app.AddSystem(core.PostUpdate, core.System{
		Name:      "test.view",
		WritesRes: core.Types(core.T[*gfx.Packets]()),
		Before:    []string{SystemPublish},
		Run: func(ctx *core.SystemCtx) {
			back := ctx.MustResource[*gfx.Packets]().Back()
			back.Views = append(back.Views, gfx.View{Width: 32, Height: 16, View: mgl32.Ident4(),
				Proj: gfx.PerspectiveReverseZ(1, 2, 0.1), Clear: gfx.Color{B: 1, A: 1}})
		},
	})
}

// TestDeviceLossRecovery is the forced-device-loss gate's policy (§6,
// decision 0020) with injected failures: after a lost device the plugin
// rebuilds the device and the renderer; one failed rebuild followed by a
// good one recovers; after two failed rebuilds in a row it stops trying,
// reports ErrRendererLost and draws the error screen every frame instead
// of retrying for ever or crashing.
func TestDeviceLossRecovery(t *testing.T) {
	dev := &flakyDevice{Device: null.New(null.Config{})}
	rp := NewPlugin(Config{Logger: quietLogger()})
	app := core.NewApp(&devicePlugin{dev: dev}, rp)
	if err := app.Start(); err != nil {
		t.Fatal(err)
	}
	frame := func() {
		t.Helper()
		if err := app.Frame(time.Second / 60); err != nil {
			t.Fatal(err)
		}
	}
	draws := func() uint64 { return dev.Stats().Draws }
	frame()
	first := rp.Renderer()
	look := PostProcess{Warmth: .35}
	if err := first.SetPostProcess(PostProcess{}, PostProcessVolume{Weight: 1, Radius: 2, Look: look}); err != nil {
		t.Fatal(err)
	}

	// One failure, then success: recovered.
	dev.fail.Store(true)
	rp.DeviceLost()
	frame()
	if rp.RebuildFailures() != 1 || rp.Lost() != nil || app.HasResource[gfx.Renderer]() {
		t.Fatalf("after one failed rebuild: %d failures, lost %v, renderer resource %t",
			rp.RebuildFailures(), rp.Lost(), app.HasResource[gfx.Renderer]())
	}
	dev.fail.Store(false)
	before := dev.Stats().Submits
	frame()
	r, ok := app.Resource[gfx.Renderer]()
	if rp.RebuildFailures() != 0 || rp.Lost() != nil || !ok || r == gfx.Renderer(first) || r != gfx.Renderer(rp.Renderer()) {
		t.Fatalf("after a good rebuild: %d failures, lost %v, new renderer %t", rp.RebuildFailures(), rp.Lost(), ok && r != gfx.Renderer(first))
	}
	if dev.rebuilds.Load() != 2 || dev.Stats().Submits == before {
		t.Fatalf("%d device rebuilds (want one per attempt, 2), drew %t", dev.rebuilds.Load(), dev.Stats().Submits != before)
	}
	if got := rp.Renderer().PostProcessAt(mgl32.Vec3{}); got != look {
		t.Fatal("lost local look on rebuild", got)
	}
	frame() // and it keeps drawing
	if rp.ErrorFrames() != 0 {
		t.Fatal("the error screen showed while recovering")
	}

	// Two failures in a row: the error screen, and no more attempts.
	dev.fail.Store(true)
	rp.DeviceLost()
	frame()
	if rp.Lost() != nil {
		t.Fatal("gave up after one failure")
	}
	frame()
	if !errors.Is(rp.Lost(), ErrRendererLost) || !errors.Is(rp.Lost(), errInjected) || !errors.Is(rp.Err(), ErrRendererLost) {
		t.Fatalf("after two failed rebuilds: Lost %v, Err %v", rp.Lost(), rp.Err())
	}
	attempts, drawn := dev.failed.Load(), draws()
	for range 5 {
		frame()
	}
	if dev.failed.Load() != attempts {
		t.Fatalf("it kept retrying: %d more attempts", dev.failed.Load()-attempts)
	}
	if rp.ErrorFrames() != 6 || draws() != drawn {
		t.Fatalf("%d error-screen frames (want 6: the one it gave up in and 5 more), %d draws besides", rp.ErrorFrames(), draws()-drawn)
	}
	px := make([]byte, 32*16*4)
	if err := rp.ReadErrorScreen(0, px); err != nil {
		t.Fatal(err)
	}
	next := null.New(null.Config{})
	if err := rp.Rebuild(app, next); err != nil {
		t.Fatal(err)
	}
	if rp.errLast != 0 || len(rp.errTargets) != 0 {
		t.Fatal("error frame resources survived device switch")
	}
	if err := dev.Close(); err != nil {
		t.Fatalf("old device Close: %v", err)
	}
	frame()
	if err := app.Shutdown(); err != nil {
		t.Fatal(err)
	}
	if err := next.Close(); err != nil {
		t.Fatalf("device Close: %v", err) // fails on leaked handles
	}
}

type unavailableDevice struct{ *null.Device }

func (d *unavailableDevice) Rebuild() error { return errInjected }

func TestUnavailableDeviceDoesNotDraw(t *testing.T) {
	dev := &unavailableDevice{null.New(null.Config{})}
	rp := NewPlugin(Config{Logger: quietLogger()})
	app := core.NewApp(&devicePlugin{dev: dev}, rp)
	if err := app.Start(); err != nil {
		t.Fatal(err)
	}
	rp.DeviceLost()
	for range MaxRebuildFailures + 1 {
		if err := app.Frame(time.Second / 60); err != nil {
			t.Fatal(err)
		}
	}
	if !errors.Is(rp.Lost(), errInjected) || rp.ErrorFrames() != 0 {
		t.Fatalf("lost %v, frames %d", rp.Lost(), rp.ErrorFrames())
	}
	if err := app.Shutdown(); err != nil {
		t.Error(err)
	}
	if err := dev.Close(); err != nil {
		t.Error(err)
	}
}
