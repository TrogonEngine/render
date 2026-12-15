package window

import (
	"errors"
	"image"
	"image/color"
	"reflect"
	"strings"
	"testing"

	"github.com/gogpu/gputypes"
	gw "github.com/trogonengine/gpu"
	gogpu "github.com/trogonengine/platform"
)

// The window's draw callback gets a gogpu.Context; here gogpu's headless
// renderer makes one over an offscreen image, with the same encoder and view.
const frameSize = 16

var (
	red   = color.RGBA{255, 0, 0, 255}
	green = color.RGBA{0, 255, 0, 255}
	blue  = color.RGBA{0, 0, 255, 255}
	black = color.RGBA{0, 0, 0, 255}
)

func headless(t *testing.T) *gogpu.Renderer {
	t.Helper()
	r, err := gogpu.NewHeadlessRenderer()
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { r.Destroy(); r.ReleaseInstance() })
	return r
}

// device is r's device, which gogpu exports only through a running window.
func device(r *gogpu.Renderer) *gw.Device {
	return (*gw.Device)(reflect.ValueOf(r).Elem().FieldByName("device").UnsafePointer())
}

// drawHalf runs draw as the window's draw half and returns the frame.
func drawHalf(t *testing.T, r *gogpu.Renderer, p *Plugin, draw func()) *image.RGBA {
	t.Helper()
	img, err := r.RenderToImage(frameSize, frameSize, func(dc *gogpu.Context) {
		p.dc, p.asked, p.gotImage = dc, false, false
		draw()
		if p.panel != nil {
			p.panel.Destroy()
			p.panel, p.panelImage = nil, nil
		}
		p.dc = nil
	})
	if err != nil {
		t.Fatal(err)
	}
	return img
}

// scene fills the frame the way the renderer does: through gfx.Surface, in a
// command buffer submitted on its own.
func scene(t *testing.T, dev *gw.Device, p *Plugin, c gputypes.Color) {
	t.Helper()
	view, _, _, ok := p.Frame()
	if !ok {
		t.Fatal("no frame")
	}
	enc, err := dev.CreateCommandEncoder(nil)
	if err != nil {
		t.Fatal(err)
	}
	pass, err := enc.BeginRenderPass(&gw.RenderPassDescriptor{ColorAttachments: []gw.RenderPassColorAttachment{{
		View: view.(*gw.TextureView), LoadOp: gputypes.LoadOpClear, StoreOp: gputypes.StoreOpStore, ClearValue: c,
	}}})
	if err == nil {
		err = pass.End()
	}
	if err != nil {
		t.Fatal(err)
	}
	cmd, err := enc.Finish()
	if err != nil {
		t.Fatal(err)
	}
	if _, err := dev.Queue().Submit(cmd); err != nil {
		t.Fatal(err)
	}
}

// leftHalf returns a DrawFrame callback that records a green left half into
// the frame's encoder and keeps the rest.
func leftHalf(t *testing.T, dev *gw.Device) func(FrameTarget) error {
	t.Helper()
	sh, err := dev.CreateShaderModule(&gw.ShaderModuleDescriptor{WGSL: `
@vertex fn vs(@builtin(vertex_index) i: u32) -> @builtin(position) vec4f {
	var p = array<vec2f, 6>(vec2f(-1, -1), vec2f(0, -1), vec2f(0, 1), vec2f(-1, -1), vec2f(0, 1), vec2f(-1, 1));
	return vec4f(p[i], 0, 1);
}
@fragment fn fs() -> @location(0) vec4f { return vec4f(0, 1, 0, 1); }`})
	if err != nil {
		t.Fatal(err)
	}
	layout, err := dev.CreatePipelineLayout(&gw.PipelineLayoutDescriptor{})
	if err != nil {
		t.Fatal(err)
	}
	pipe, err := dev.CreateRenderPipeline(&gw.RenderPipelineDescriptor{
		Layout:      layout,
		Vertex:      gw.VertexState{Module: sh, EntryPoint: "vs"},
		Primitive:   gputypes.PrimitiveState{Topology: gputypes.PrimitiveTopologyTriangleList},
		Multisample: gputypes.DefaultMultisampleState(),
		Fragment: &gw.FragmentState{Module: sh, EntryPoint: "fs", Targets: []gputypes.ColorTargetState{{
			Format: gputypes.TextureFormatBGRA8Unorm, WriteMask: gputypes.ColorWriteMaskAll,
		}}},
	})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { pipe.Release(); layout.Release(); sh.Release() })
	return func(f FrameTarget) error {
		if f.Width != frameSize || f.Height != frameSize || f.ScaleFactor != 1 {
			t.Errorf("target is %dx%d at %g", f.Width, f.Height, f.ScaleFactor)
		}
		pass, err := (*gw.CommandEncoder)(f.Encoder.Pointer()).BeginRenderPass(&gw.RenderPassDescriptor{ColorAttachments: []gw.RenderPassColorAttachment{{
			View: (*gw.TextureView)(f.View.Pointer()), LoadOp: gputypes.LoadOpLoad, StoreOp: gputypes.StoreOpStore,
		}}})
		if err != nil {
			return err
		}
		pass.SetPipeline(pipe)
		pass.Draw(gputypes.DrawArgs{VertexCount: 6, InstanceCount: 1})
		return pass.End()
	}
}

func wantHalves(t *testing.T, img *image.RGBA, left, right color.RGBA) {
	t.Helper()
	if got := img.RGBAAt(4, 8); got != left {
		t.Errorf("left half is %v, want %v", got, left)
	}
	if got := img.RGBAAt(12, 8); got != right {
		t.Errorf("right half is %v, want %v", got, right)
	}
}

func fill(c color.RGBA, r image.Rectangle) *image.RGBA {
	img := image.NewRGBA(image.Rect(0, 0, frameSize, frameSize))
	for y := r.Min.Y; y < r.Max.Y; y++ {
		for x := r.Min.X; x < r.Max.X; x++ {
			img.SetRGBA(x, y, c)
		}
	}
	return img
}

// DrawFrame draws over a scene submitted before it and keeps the rest of it.
func TestDrawFrameOverScene(t *testing.T) {
	r, p := headless(t), New(Config{})
	ui := leftHalf(t, device(r))
	img := drawHalf(t, r, p, func() {
		scene(t, device(r), p, gputypes.Color{B: 1, A: 1})
		acquired := p.acquired.Load()
		if err := p.DrawFrame(ui); err != nil {
			t.Error(err)
		}
		if !p.asked || !p.gotImage || p.acquired.Load() != acquired {
			t.Errorf("asked %v, gotImage %v, acquired moved %v", p.asked, p.gotImage, p.acquired.Load() != acquired)
		}
	})
	wantHalves(t, img, green, blue)
}

// Calls land in the order they are made: DrawFrame over an earlier overlay,
// a later overlay over both, and neither clears what is under it.
func TestDrawFrameOrder(t *testing.T) {
	r, p := headless(t), New(Config{})
	ui := leftHalf(t, device(r))
	img := drawHalf(t, r, p, func() {
		scene(t, device(r), p, gputypes.Color{B: 1, A: 1})
		if err := p.DrawOverlay(fill(red, image.Rect(0, 0, frameSize, frameSize))); err != nil {
			t.Error(err)
		}
		if err := p.DrawFrame(ui); err != nil {
			t.Error(err)
		}
	})
	wantHalves(t, img, green, red)

	img = drawHalf(t, r, p, func() {
		scene(t, device(r), p, gputypes.Color{B: 1, A: 1})
		if err := p.DrawFrame(ui); err != nil {
			t.Error(err)
		}
		if err := p.DrawOverlay(fill(red, image.Rect(0, 0, frameSize, 4))); err != nil {
			t.Error(err)
		}
	})
	wantHalves(t, img, green, blue)
	if got := img.RGBAAt(4, 1); got != red {
		t.Errorf("the later overlay is %v, want %v", got, red)
	}
}

// A frame with no scene starts black, and counts as an acquired image.
func TestDrawFrameWithoutScene(t *testing.T) {
	r, p := headless(t), New(Config{})
	ui := leftHalf(t, device(r))
	img := drawHalf(t, r, p, func() {
		if err := p.DrawFrame(ui); err != nil {
			t.Error(err)
		}
		if !p.asked || !p.gotImage || p.acquired.Load() == 0 {
			t.Errorf("asked %v, gotImage %v, acquired %d", p.asked, p.gotImage, p.acquired.Load())
		}
	})
	wantHalves(t, img, green, black)
}

// A failed callback reports its error and leaves the scene under the
// overlays that follow.
func TestDrawFrameCallbackError(t *testing.T) {
	r, p := headless(t), New(Config{})
	boom := errors.New("boom")
	img := drawHalf(t, r, p, func() {
		scene(t, device(r), p, gputypes.Color{B: 1, A: 1})
		if err := p.DrawFrame(func(FrameTarget) error { return boom }); !errors.Is(err, boom) {
			t.Errorf("DrawFrame = %v, want %v", err, boom)
		}
		if err := p.DrawOverlay(fill(red, image.Rect(0, 0, 8, frameSize))); err != nil {
			t.Error(err)
		}
	})
	wantHalves(t, img, red, blue)
}

func TestDrawFrameSkips(t *testing.T) {
	p := New(Config{})
	never := func(FrameTarget) error { t.Error("drew without a frame"); return nil }
	if err := p.DrawFrame(never); err == nil || !strings.Contains(err.Error(), "outside FrameDraw") {
		t.Errorf("outside the draw half: %v", err)
	}

	// Outside RenderToImage the context's surface is not configured, as a
	// minimized window's is not: it has no image and no size.
	r := headless(t)
	var dc *gogpu.Context
	if _, err := r.RenderToImage(1, 1, func(c *gogpu.Context) { dc = c }); err != nil {
		t.Fatal(err)
	}
	p.dc, p.asked = dc, false
	if err := p.DrawFrame(never); err != nil {
		t.Errorf("no image: %v", err)
	}
	if !p.asked || p.gotImage {
		t.Errorf("no image: asked %v, gotImage %v", p.asked, p.gotImage)
	}
}

// When the scene asked for the image and got none, a second try could still
// succeed and present the UI over black, so DrawFrame does not make one.
func TestDrawFrameAfterMissedScene(t *testing.T) {
	r, p := headless(t), New(Config{})
	drawHalf(t, r, p, func() {
		p.asked = true
		if err := p.DrawFrame(func(FrameTarget) error { t.Error("drew without the scene"); return nil }); err != nil {
			t.Error(err)
		}
		if p.gotImage {
			t.Error("DrawFrame acquired an image")
		}
	})
}

func TestCheckFrameFormat(t *testing.T) {
	if err := checkFrameFormat(gputypes.TextureFormatBGRA8Unorm); err != nil {
		t.Error(err)
	}
	for _, f := range []gputypes.TextureFormat{gputypes.TextureFormatBGRA8UnormSrgb, gputypes.TextureFormatRGBA8Unorm} {
		if err := checkFrameFormat(f); err == nil || !strings.Contains(err.Error(), f.String()) {
			t.Errorf("%v: %v", f, err)
		}
	}
}
