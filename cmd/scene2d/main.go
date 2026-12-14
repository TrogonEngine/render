// Command scene2d opens a window and runs the 2D sample of package
// scene2d: sprites with draw order, hit testing and dragging, at an
// integer or fractional scale, alone or over the 3D test scene. It runs
// the same scene2d.Sample code as the headless test (scene2d.TestSample):
// window input events go to Sample.Apply each tick, and Sample.Frame fills
// each frame's packet.
//
//	go run ./cmd/scene2d                 fractional scale, 2D alone
//	go run ./cmd/scene2d -integer -3d    integer scale over the 3D scene
//
// Drag a coloured tile with the left mouse button: it comes to the front
// and follows the pointer. The dark bars and the yellow marker are fixed.
// Resize the window to see the scale and letterboxing change.
package main

import (
	"context"
	"flag"
	"fmt"
	"os"
	"runtime"
	"time"

	"github.com/trogonengine/core"
	"github.com/trogonengine/core/contracts/gfx"
	"github.com/trogonengine/core/contracts/platform"
	"github.com/trogonengine/render"
	"github.com/trogonengine/render/scene2d"
	"github.com/trogonengine/render/wgpu"
	"github.com/trogonengine/render/window"
)

// gogpu runs its loop on the main OS thread; macOS requires it.
func init() { runtime.LockOSThread() }

func main() {
	integer := flag.Bool("integer", false, "scale by whole pixels (letterboxed) instead of filling the window")
	over3D := flag.Bool("3d", false, "draw the sprites over the 3D test scene")
	seconds := flag.Float64("seconds", 0, "quit after this many seconds (0: run until closed)")
	flag.Parse()

	win := window.New(window.Config{Title: "Trogon 2D sample (drag the tiles)", Width: 800, Height: 480})
	s := &sample{integer: *integer, over3D: *over3D}
	app := core.NewApp(win, wgpu.NewPlugin(wgpu.Config{}), render.NewPlugin(render.Config{}), s)
	if *seconds > 0 {
		time.AfterFunc(time.Duration(*seconds*float64(time.Second)), app.RequestQuit)
	}
	if err := win.Drive(context.Background(), app); err != nil {
		fmt.Println("scene2d:", err)
		os.Exit(1)
	}
}

// sample is the plugin that runs scene2d.Sample in the app.
type sample struct {
	core.BasePlugin
	integer, over3D bool
	s               *scene2d.Sample
}

func (*sample) ID() string { return "scene2d.sample" }

func (*sample) Requires() []core.Capability {
	return []core.Capability{gfx.CapRenderer, platform.CapWindow}
}

func (p *sample) Init(app *core.App) error {
	r := app.MustResource[gfx.Renderer]()
	s, err := scene2d.NewSample(r)
	if err != nil {
		return err
	}
	s.Integer, s.Over3D = p.integer, p.over3D
	p.s = s
	if dev, ok := app.MustResource[gfx.Device]().(gfx.SurfaceDevice); ok {
		if rr, ok := r.(*render.Renderer); ok {
			if err := rr.PrewarmBuiltins(dev.SurfaceFormat()); err != nil {
				return err
			}
		}
		return s.Pass.Prewarm(dev.SurfaceFormat(), gfx.FormatRGBA8Unorm)
	}
	return nil
}

func (p *sample) Shutdown(*core.App) error {
	if p.s != nil {
		p.s.Pass.Close()
	}
	return nil
}

func (p *sample) Build(app *core.App) error {
	if err := app.AddSystem(core.FixedUpdate, core.System{
		Name:      "scene2d.input",
		ReadsRes:  core.Types(core.T[*core.InputSnapshot]()),
		WritesRes: core.Types(core.T[gfx.Renderer]()),
		Run: func(ctx *core.SystemCtx) {
			p.s.Apply(ctx.MustResource[*core.InputSnapshot]().Events()...)
		},
	}); err != nil {
		return err
	}
	return app.AddSystem(core.PostUpdate, core.System{
		Name:      "scene2d.extract",
		ReadsRes:  core.Types(core.T[platform.Window]()),
		WritesRes: core.Types(core.T[*gfx.Packets](), core.T[gfx.Renderer]()),
		Before:    []string{render.SystemPublish},
		Run: func(ctx *core.SystemCtx) {
			pk := ctx.MustResource[*gfx.Packets]()
			pk.Invalidate()
			if !pk.Extract(ctx.Time()) {
				return
			}
			w, h := ctx.MustResource[platform.Window]().FramebufferSize()
			if w <= 0 || h <= 0 {
				return
			}
			p.s.Frame(pk.Back(), uint32(w), uint32(h), gfx.TargetSurface)
		},
	})
}
