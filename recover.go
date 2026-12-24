package render

import (
	"errors"
	"fmt"

	"github.com/trogonengine/core"
	"github.com/trogonengine/core/contracts/gfx"
)

// MaxRebuildFailures is how many rebuilds in a row may fail after a lost
// device before the plugin gives up and shows the error screen (§6).
const MaxRebuildFailures = 2

// ErrorScreenColor is the error screen: every view is cleared to it, and
// nothing else is drawn, once the plugin has given up on a lost device.
// Read back as RGBA8 it is (153, 0, 51, 255).
func ErrorScreenColor() gfx.Color { return gfx.Color{R: 0.6, G: 0, B: 0.2, A: 1} }

// ErrRendererLost is what [Plugin.Lost] and [Plugin.Err] report once
// [MaxRebuildFailures] rebuilds have failed: the plugin no longer tries,
// and draws the error screen only if it still has a usable device.
var ErrRendererLost = errors.New("render: the renderer could not be rebuilt after a lost device")

// errorTarget is the offscreen texture the error screen clears for one
// view.
type errorTarget struct {
	tex  gfx.TextureID
	w, h uint32
}

// DeviceLost tells the plugin that its device was lost, or its GPU
// objects are otherwise gone. Any goroutine may call it (a device-lost
// callback, a test that destroys the device). From the next draw half on,
// the draw system rebuilds, once per frame until it succeeds: the device,
// when it is a [gfx.RebuildableDevice], then the renderer on it, which is
// stored as the new [gfx.Renderer] resource. Whoever owns uploads makes
// them again on the new renderer (plugins/scenerender does so by itself).
// After [MaxRebuildFailures] failed rebuilds in a row it stops trying,
// reports [ErrRendererLost] through [Plugin.Lost] and [Plugin.Err], and
// every view shows the error screen if the device itself recovered.
func (p *Plugin) DeviceLost() { p.lost.Store(true) }

// Lost returns the error that made the plugin give up on a lost device,
// wrapping [ErrRendererLost]; nil while it renders or is still trying.
func (p *Plugin) Lost() error { return p.gaveUp }

// RebuildFailures returns how many rebuilds after a lost device have
// failed in a row.
func (p *Plugin) RebuildFailures() int { return p.rebuildFails }

// ErrorFrames returns how many frames drew the error screen.
func (p *Plugin) ErrorFrames() uint64 { return p.errorFrames }

// recoverDevice runs at the start of the draw system: one rebuild attempt
// per frame while the device is lost and the plugin has not given up.
func (p *Plugin) recoverDevice(app *core.App) {
	if p.gaveUp != nil || !p.lost.Load() {
		return
	}
	err := p.rebuildAfterLoss(app)
	if err == nil {
		p.lost.Store(false)
		p.rebuildFails = 0
		p.r.log.Info("render: rebuilt the device and the renderer after a lost device")
		return
	}
	p.rebuildFails++
	if p.rebuildFails < MaxRebuildFailures {
		p.r.log.Warn("render: rebuild after a lost device failed; trying again next frame",
			"attempt", p.rebuildFails, "err", err)
		return
	}
	p.gaveUp = fmt.Errorf("%w: %d rebuilds failed, the last: %w", ErrRendererLost, p.rebuildFails, err)
	p.r.log.Error("render: giving up on the lost device", "err", p.gaveUp)
	p.fail(p.gaveUp)
}

// rebuildAfterLoss closes the renderer (once), rebuilds the device if it
// can be, and makes a new renderer on it.
func (p *Plugin) rebuildAfterLoss(app *core.App) error {
	if !p.r.closed {
		app.RemoveResource[gfx.Renderer]()
		if err := p.r.Close(); err != nil {
			p.r.log.Warn("render: closing the renderer of a lost device", "err", err)
		}
	}
	if rd, ok := p.dev.(gfx.RebuildableDevice); ok {
		// Objects still alive were freed with the old device: reported, not fatal.
		if err := rd.Rebuild(); err != nil && !errors.Is(err, gfx.ErrLeakedHandles) {
			p.deviceUnavailable = true
			return fmt.Errorf("render: rebuilding the device: %w", err)
		} else if err != nil {
			p.r.log.Warn("render: rebuilding the device", "err", err)
		}
	}
	p.deviceUnavailable = false
	r, err := New(p.dev, p.Config)
	if err != nil {
		return fmt.Errorf("render: rebuilding the renderer: %w", err)
	}
	// These settings contain no device handles.
	r.post, r.cfg.ToneCurve, r.cfg.PixelGI = p.r.post, p.r.cfg.ToneCurve, p.r.cfg.PixelGI
	if err := r.uploadColorTables(p.r.look.tables.list); err != nil {
		return errors.Join(err, r.Close())
	}
	if err := r.shared.images.carry(r, &p.r.shared.images); err != nil {
		return fmt.Errorf("render: light images: %w", errors.Join(err, r.Close()))
	}
	p.r = r
	app.SetResource[gfx.Renderer](r)
	return nil
}

// drawError draws the error screen: each view of pk cleared to
// ErrorScreenColor, a surface view in the window's image and an offscreen view
// in a texture of its own ([Plugin.ReadErrorScreen] reads it). A failure
// is counted, not fatal: on a device that is truly gone there is nothing
// left to draw with.
func (p *Plugin) drawError(pk *gfx.FramePacket) {
	l := &p.errList
	l.Reset()
	for i := range pk.Views {
		if target, ok := p.errorTarget(i, &pk.Views[i]); ok {
			l.BeginPass(gfx.RenderPassDesc{Color: gfx.ColorAttachment{Target: target, Clear: ErrorScreenColor()}})
			l.EndPass()
		}
	}
	if l.Len() == 0 {
		return
	}
	idx, err := p.dev.Submit(l)
	if err != nil {
		p.fail(fmt.Errorf("render: drawing the error screen: %w", err))
		return
	}
	p.errLast = idx
	p.errorFrames++
}

// errorTarget returns the texture the error screen clears for view i.
func (p *Plugin) errorTarget(i int, v *gfx.View) (gfx.TextureID, bool) {
	if v.Target == gfx.TargetSurface || v.Target == gfx.TargetPanel {
		sd, ok := p.dev.(gfx.SurfaceDevice)
		if !ok {
			return 0, false
		}
		st, ok, err := sd.AcquireSurface()
		if err != nil || !ok {
			return 0, false
		}
		return st.Texture, true
	}
	if v.Width == 0 || v.Height == 0 {
		return 0, false
	}
	for len(p.errTargets) <= i {
		p.errTargets = append(p.errTargets, errorTarget{})
	}
	t := &p.errTargets[i]
	if t.tex != 0 && t.w == v.Width && t.h == v.Height {
		return t.tex, true
	}
	p.freeErrorTarget(t)
	tex, err := p.dev.CreateTexture(&gfx.TextureDesc{Label: fmt.Sprintf("error_screen.view%d", i), Width: v.Width, Height: v.Height,
		Format: gfx.FormatRGBA8Unorm, Usage: gfx.TextureRenderTarget | gfx.TextureCopySrc, Tag: gfx.MemRenderTarget})
	if err != nil {
		return 0, false
	}
	*t = errorTarget{tex: tex, w: v.Width, h: v.Height}
	return tex, true
}

// freeErrorTarget releases t's texture once the GPU is done with it.
func (p *Plugin) freeErrorTarget(t *errorTarget) {
	if t.tex == 0 {
		return
	}
	if p.errLast != 0 {
		_ = p.dev.Wait(p.errLast)
	}
	_ = p.dev.Release(t.tex.Resource())
	*t = errorTarget{}
}

// freeErrorTargets releases every error-screen texture.
func (p *Plugin) freeErrorTargets() {
	for i := range p.errTargets {
		p.freeErrorTarget(&p.errTargets[i])
	}
	p.errTargets = p.errTargets[:0]
	p.errLast = 0
}

// ReadErrorScreen reads view i of the last error screen as RGBA8, top
// row first, like [gfx.Renderer.ReadView]. It fails unless the plugin has
// given up and drew view i offscreen.
func (p *Plugin) ReadErrorScreen(i int, dst []byte) error {
	if p.gaveUp == nil || i < 0 || i >= len(p.errTargets) || p.errTargets[i].tex == 0 {
		return fmt.Errorf("render: view %d shows no error screen", i)
	}
	if p.errLast != 0 {
		if err := p.dev.Wait(p.errLast); err != nil {
			return err
		}
	}
	return gfx.ReadPixels(p.dev, p.errTargets[i].tex, gfx.FormatRGBA8Unorm, dst)
}
