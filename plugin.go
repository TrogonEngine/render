package render

import (
	"errors"
	"fmt"
	"sync/atomic"

	"github.com/trogonengine/core"
	"github.com/trogonengine/core/contracts/gfx"
)

// Names of the systems the plugin adds. Extraction systems run in
// PostUpdate before SystemPublish and write [gfx.Packets.Back]; a system
// that must run in the draw half before the frame is drawn (a renderer
// rebuild, say) declares Before: SystemDraw.
const (
	SystemPublish = "render.publish"
	SystemDraw    = "render.draw"
)

// Plugin provides [gfx.CapRenderer]. It requires [gfx.CapDevice]: Init
// reads the [gfx.Device] resource the backend plugin stored and stores the
// renderer as the [gfx.Renderer] resource. Shutdown closes the renderer
// before the backend closes the device (reverse order).
//
// It also runs the frame-packet hand-off of the single loop (§3 stages 4
// and 5). Build stores a [*gfx.Packets] resource and adds two systems:
//
//   - SystemPublish, in PostUpdate: stamps the back packet with the frame,
//     tick and alpha, and publishes it. Extraction systems run before it
//     (Before: SystemPublish) and append views and instances to the back
//     packet, with transforms already blended by the frame's alpha. On a
//     frame that ran no tick and changed nothing, extraction is skipped
//     and the front packet is kept (see [gfx.Packets.Extract]).
//   - SystemDraw, in Render: draws the front packet, if it has a view: a
//     kept packet is drawn again. It first makes one rebuild attempt after
//     a lost device, so it writes the gfx.Renderer resource; once the
//     plugin has given up, it draws the error screen instead.
//
// A frame whose draw fails does not stop the loop: the error is logged
// once, kept in [Plugin.Err], and counted. After [Plugin.DeviceLost] the
// draw system rebuilds the device and the renderer, and after
// [MaxRebuildFailures] failed rebuilds it shows the error screen.
type Plugin struct {
	core.BasePlugin
	Config Config
	r      *Renderer
	dev    gfx.Device

	failures atomic.Uint64
	err      atomic.Pointer[error]

	// Device-loss recovery (recover.go). Everything but lost is used
	// only by the draw system and Shutdown.
	lost              atomic.Bool
	rebuildFails      int
	deviceUnavailable bool
	gaveUp            error
	errTargets        []errorTarget
	errList           gfx.CommandList
	errLast           gfx.SubmissionIndex
	errorFrames       uint64
}

// NewPlugin returns a renderer plugin.
func NewPlugin(cfg Config) *Plugin { return &Plugin{Config: cfg} }

// ID implements [core.Plugin].
func (*Plugin) ID() string { return "render" }

// Provides implements [core.Plugin].
func (*Plugin) Provides() []core.Capability { return []core.Capability{gfx.CapRenderer} }

// Requires implements [core.Plugin].
func (*Plugin) Requires() []core.Capability { return []core.Capability{gfx.CapDevice} }

// Build stores the packet hand-off and adds the publish and draw systems.
func (p *Plugin) Build(app *core.App) error {
	app.SetResource[*gfx.Packets](&gfx.Packets{})
	packets := core.Types(core.T[*gfx.Packets]())
	if err := app.AddSystem(core.PostUpdate, core.System{
		Name:      SystemPublish,
		WritesRes: packets,
		Run: func(ctx *core.SystemCtx) {
			pk := ctx.MustResource[*gfx.Packets]()
			t := ctx.Time()
			back := pk.Back()
			back.Frame, back.Tick, back.Alpha = t.Frame, t.Tick, t.Alpha
			pk.Publish()
		},
	}); err != nil {
		return err
	}
	return app.AddSystem(core.Render, core.System{
		Name:      SystemDraw,
		ReadsRes:  core.Types(core.T[*gfx.Packets]()),
		WritesRes: core.Types(core.T[gfx.Renderer]()),
		Run: func(ctx *core.SystemCtx) {
			p.recoverDevice(app)
			packets := ctx.MustResource[*gfx.Packets]()
			front, ok := packets.Front()
			if p.gaveUp != nil {
				if ok && !p.deviceUnavailable {
					p.drawError(front)
				}
				return
			}
			if !ok || len(front.Views) == 0 {
				return
			}
			r, ok := ctx.Resource[gfx.Renderer]()
			if !ok {
				return
			}
			var err error
			if renderer, ok := r.(*Renderer); ok && renderer.cfg.RedrawOnChange {
				_, err = renderer.drawScene(renderer.publishedScene(packets, front), front)
			} else {
				err = r.Render(front)
			}
			if err != nil {
				p.fail(err)
			}
		},
	})
}

// fail records a failed frame.
func (p *Plugin) fail(err error) {
	if p.failures.Add(1) == 1 {
		p.r.log.Error("render: frame failed; later failures are only counted", "err", err)
	}
	p.err.Store(&err)
}

// Err returns the error of the latest failed frame, or nil.
func (p *Plugin) Err() error {
	if e := p.err.Load(); e != nil {
		return *e
	}
	return nil
}

// Failures returns how many frames failed to draw.
func (p *Plugin) Failures() uint64 { return p.failures.Load() }

// Init creates the renderer.
func (p *Plugin) Init(app *core.App) error {
	dev, ok := app.Resource[gfx.Device]()
	if !ok || dev == nil {
		return errors.New("render: no gfx.Device resource; the gfx.device provider must store one in Init")
	}
	r, err := New(dev, p.Config)
	if err != nil {
		return err
	}
	p.r, p.dev = r, dev
	app.SetResource[gfx.Renderer](r)
	return nil
}

// Rebuild closes the renderer, freeing every GPU object it made, and
// creates a new one on the device, which may be a new device (pass nil to
// keep the current one). It is the renderer's half of recovering from a
// lost device (§6): whoever owns the meshes uploads them again afterwards;
// mesh IDs of the old renderer are not valid in the new one. Call it in the
// draw half, outside Render (a system ordered Before: SystemDraw), or
// between frames.
func (p *Plugin) Rebuild(app *core.App, dev gfx.Device) error {
	if p.r == nil {
		return errors.New("render: Rebuild before Init")
	}
	closeErr := p.r.Close()
	if dev == nil {
		dev = p.dev
	}
	r, err := New(dev, p.Config)
	if err != nil {
		app.RemoveResource[gfx.Renderer]()
		return errors.Join(closeErr, fmt.Errorf("render: rebuild: %w", err))
	}
	// Submission indices and error-screen textures belong to the old device.
	p.freeErrorTargets()
	p.r, p.dev = r, dev
	app.SetResource[gfx.Renderer](r)
	// A rebuild that works ends a device loss, given up on or not.
	p.lost.Store(false)
	p.rebuildFails, p.gaveUp = 0, nil
	p.deviceUnavailable = false
	return closeErr
}

// Shutdown closes the renderer.
func (p *Plugin) Shutdown(app *core.App) error {
	app.RemoveResource[gfx.Renderer]()
	app.RemoveResource[*gfx.Packets]()
	if p.r == nil {
		return nil
	}
	p.freeErrorTargets()
	return p.r.Close()
}

// Renderer returns the renderer after Init.
func (p *Plugin) Renderer() *Renderer { return p.r }
