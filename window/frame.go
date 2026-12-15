package window

import (
	"errors"
	"fmt"
	"unsafe"

	"github.com/gogpu/gpucontext"
	"github.com/gogpu/gputypes"
	gw "github.com/trogonengine/gpu"
)

// FrameTarget is the window's current frame, lent to the callback of
// [Plugin.DrawFrame]. Nothing in it may be kept after the callback returns.
type FrameTarget struct {
	// View is the image being drawn, a *wgpu.TextureView handle. Its format
	// is BGRA8Unorm (not sRGB). It holds what the frame drew so far, so a
	// pass on it must load it, not clear it.
	View gpucontext.TextureView
	// Width and Height are the view's size in physical pixels, and
	// ScaleFactor the physical pixels per logical one.
	Width, Height uint32
	ScaleFactor   float64
	// Encoder is the frame's *wgpu.CommandEncoder handle, never nil. The
	// window submits it after the draw half, before it presents. It already
	// holds the panels and overlays drawn so far, while the renderer submits
	// the scene on its own: passes recorded here land over both. Work on
	// View submitted on the queue instead would land under those panels.
	// Do not finish, submit or discard it.
	Encoder gpucontext.CommandEncoder
}

// DrawFrame lends the window's current frame to draw, to record GPU work over
// what the frame holds so far: a UI over the 3D scene, without the upload
// that [Plugin.DrawOverlay] needs. Call it in the draw half after the scene
// is rendered ([render.SystemDraw]), in every frame the UI should show in.
// What is drawn later, the panels and overlays included, lands on top. In a
// frame without a scene the view starts opaque black.
//
// draw uses the device of [Plugin.Host], a [gpucontext.DeviceProvider]. It
// runs before DrawFrame returns, which passes its error on. It is not called,
// and DrawFrame returns nil, when the frame has no image: a minimized window,
// a surface being recreated, or a scene that asked for the image in vain.
//
// [render.SystemDraw]: https://pkg.go.dev/github.com/trogonengine/render#SystemDraw
func (p *Plugin) DrawFrame(draw func(FrameTarget) error) error {
	if p.dc == nil {
		return errors.New("window: DrawFrame outside FrameDraw")
	}
	if p.asked && !p.gotImage {
		return nil // the scene got no image: do not present one without it
	}
	drawn := p.gotImage
	image, w, h, ok := p.Frame()
	if !ok {
		return nil
	}
	if err := checkFrameFormat(p.dc.Format()); err != nil {
		return err
	}
	if !drawn {
		// A new swapchain image has undefined contents. CommandEncoder
		// records the clear before it lends the encoder.
		p.dc.Clear(0, 0, 0, 1)
	}
	enc := p.dc.CommandEncoder()
	if enc == nil {
		return errors.New("window: the frame has no command encoder")
	}
	// Later panels and overlays must load the view, even if draw fails.
	p.dc.MarkPreserveContent()
	return draw(FrameTarget{
		View:        gpucontext.NewTextureView(unsafe.Pointer(image.(*gw.TextureView))),
		Width:       w,
		Height:      h,
		ScaleFactor: p.dc.ScaleFactor(),
		Encoder:     gpucontext.NewCommandEncoder(unsafe.Pointer(enc)),
	})
}

// checkFrameFormat refuses a surface whose format is not the one FrameTarget
// promises: pipelines built for it would fail on the view or, on an sRGB
// one, draw the wrong colours.
func checkFrameFormat(f gputypes.TextureFormat) error {
	if f != gputypes.TextureFormatBGRA8Unorm {
		return fmt.Errorf("window: DrawFrame needs a BGRA8Unorm surface, the window's is %v", f)
	}
	return nil
}
