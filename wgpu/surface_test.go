package wgpu

import (
	"errors"
	"log/slog"
	"os"
	"testing"

	"github.com/gogpu/gpucontext"
	"github.com/gogpu/gputypes"
	gw "github.com/trogonengine/gpu"

	"github.com/trogonengine/core"
	"github.com/trogonengine/core/contracts/gfx"
)

// fakeWindow stands in for a window library that owns the device and the
// swapchain (gogpu): its "swapchain image" is a texture it made itself.
type fakeWindow struct {
	owner *Device // the device the "library" opened
	tex   *gw.Texture
	view  *gw.TextureView
	w, h  uint32
	noImg bool
}

func (f *fakeWindow) Host() any { return fakeProvider{f.owner} }

func (f *fakeWindow) Frame() (any, uint32, uint32, bool) {
	if f.noImg {
		return nil, 0, 0, false
	}
	return f.view, f.w, f.h, true
}

type fakeProvider struct{ d *Device }

func (p fakeProvider) Device() gpucontext.Device { return gw.DeviceToHandle(p.d.dev) }
func (p fakeProvider) Queue() gpucontext.Queue   { return gw.QueueToHandle(p.d.queue) }
func (p fakeProvider) SurfaceFormat() gputypes.TextureFormat {
	return gputypes.TextureFormatRGBA8Unorm
}
func (p fakeProvider) Adapter() gpucontext.Adapter         { return gw.AdapterToHandle(p.d.ad) }
func (p fakeProvider) AdapterInfo() gpucontext.AdapterInfo { return gpucontext.AdapterInfo{} }
func (p fakeProvider) Features() gputypes.Features         { return 0 }
func (p fakeProvider) DownlevelCapabilities() gputypes.DownlevelCapabilities {
	return gputypes.DownlevelCapabilities{}
}

func newFakeWindow(t *testing.T) *fakeWindow {
	t.Helper()
	owner := openTest(t)
	f := &fakeWindow{owner: owner, w: 16, h: 16}
	var err error
	f.tex, err = owner.dev.CreateTexture(&gw.TextureDescriptor{Label: "swapchain", Size: gw.Extent3D{Width: 16, Height: 16, DepthOrArrayLayers: 1},
		MipLevelCount: 1, SampleCount: 1, Dimension: gputypes.TextureDimension2D, Format: gputypes.TextureFormatRGBA8Unorm,
		Usage: gputypes.TextureUsageRenderAttachment | gputypes.TextureUsageCopySrc})
	if err != nil {
		t.Fatal(err)
	}
	if f.view, err = owner.dev.CreateTextureView(f.tex, nil); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		f.view.Release()
		f.tex.Release()
		if err := owner.Close(); err != nil {
			t.Error(err)
		}
	})
	return f
}

// Adopt wraps the window library's device and draws into its swapchain
// image; Close leaves the library's device and image alone.
func TestAdoptDrawsIntoSurface(t *testing.T) {
	win := newFakeWindow(t)
	d, err := Adopt(win)
	if err != nil {
		t.Fatal(err)
	}
	if !d.Adopted() || d.dev != win.owner.dev {
		t.Fatal("Adopt did not wrap the library's device")
	}
	st, ok, err := d.AcquireSurface()
	if err != nil || !ok || st.Width != 16 || st.Format != gfx.FormatRGBA8Unorm {
		t.Fatalf("AcquireSurface = %+v, %v, %v", st, ok, err)
	}
	again, _, _ := d.AcquireSurface()
	if again.Texture != st.Texture {
		t.Fatalf("the surface handle changed between frames: %v then %v", st.Texture, again.Texture)
	}
	if n := d.Stats().Live.Total(); n != 0 {
		t.Fatalf("the borrowed image counts as %d live objects", n)
	}

	_, l, free := triangleSetup(t, d)
	l.Passes[0].Color.Target = st.Texture // draw into the window instead
	if _, err := d.Submit(l); err != nil {
		t.Fatal(err)
	}
	free()
	if err := d.Release(st.Texture.Resource()); err != nil {
		t.Fatalf("releasing the borrowed image: %v", err)
	}
	if err := d.Close(); err != nil {
		t.Fatalf("Close: %v", err)
	}
	// The library's device and image are still alive: read the image back
	// through the library's own device.
	owned, err := win.owner.adoptTexture(win.tex, 16, 16)
	if err != nil {
		t.Fatal(err)
	}
	px := make([]byte, 16*16*4)
	if err := win.owner.ReadTexture(owned, px); err != nil {
		t.Fatal(err)
	}
	if px[0] != 255 || px[2] != 0 {
		t.Fatalf("pixel = %v, want the triangle's orange", px[:4])
	}
	win.owner.mu.Lock()
	win.owner.textures.Remove(handleOf(owned))
	win.owner.mu.Unlock()

	if errs := d.Rebuild(); !errors.Is(errs, gfx.ErrUnsupported) {
		t.Fatalf("Rebuild of an adopted device = %v, want ErrUnsupported", errs)
	}
}

func TestAcquireSurfaceWithoutImage(t *testing.T) {
	win := newFakeWindow(t)
	win.noImg = true
	d, err := Adopt(win)
	if err != nil {
		t.Fatal(err)
	}
	defer d.Close()
	if _, ok, err := d.AcquireSurface(); ok || err != nil {
		t.Fatalf("AcquireSurface with no image = %v, %v", ok, err)
	}
}

func TestAdoptRejectsForeignHost(t *testing.T) {
	if _, err := Adopt(foreignSurface{}); !errors.Is(err, ErrNotAdopted) {
		t.Fatalf("Adopt = %v, want ErrNotAdopted", err)
	}
	d := openTest(t)
	defer d.Close()
	if _, _, err := d.AcquireSurface(); !errors.Is(err, gfx.ErrUnsupported) {
		t.Fatalf("AcquireSurface on a windowless device = %v, want ErrUnsupported", err)
	}
}

type foreignSurface struct{}

func (foreignSurface) Host() any                          { return 42 }
func (foreignSurface) Frame() (any, uint32, uint32, bool) { return nil, 0, 0, false }

// The device-loss recovery path (§6, decision 0020): release the device,
// request a new one from the same adapter, and draw the same pixels. With
// GOD3_GFX_BACKEND=vulkan and GOD3_GFX_DEBUG=1 it runs under the
// validation layers and fails on any validation error.
func TestDeviceRebuild(t *testing.T) {
	log := &logCounter{}
	cfg := Config{Backend: testBackend()}
	debug := testBackend() == gfx.BackendVulkan && os.Getenv("GOD3_GFX_DEBUG") == "1"
	if debug {
		cfg.Debug, cfg.Logger = true, slog.New(log)
	}
	d, err := Open(cfg)
	if errors.Is(err, gfx.ErrNoAdapter) {
		t.Skipf("no %s adapter: %v", testBackend(), err)
	}
	if err != nil {
		t.Fatal(err)
	}
	draw := func(round int) []byte {
		tex, l, free := triangleSetup(t, d)
		defer free()
		if _, err := d.Submit(l); err != nil {
			t.Fatalf("round %d: %v", round, err)
		}
		px := make([]byte, 16*16*4)
		if err := d.ReadTexture(tex, px); err != nil {
			t.Fatalf("round %d: %v", round, err)
		}
		return px
	}
	before := draw(0)
	oldDev, oldAd := d.dev, d.ad
	unavailable := errors.New("device temporarily unavailable")
	err = d.rebuild(func(*gw.DeviceDescriptor) (*gw.Device, error) { return nil, unavailable })
	if !errors.Is(err, unavailable) {
		t.Fatalf("failed request: %v", err)
	}
	if err := d.Rebuild(); err != nil {
		t.Fatalf("Rebuild: %v", err)
	}
	if d.dev == oldDev || d.ad != oldAd {
		t.Fatal("Rebuild did not make a new device on the same adapter")
	}
	after := draw(1)
	if string(before) != string(after) {
		t.Fatalf("pixels differ after the rebuild: %v then %v", before[:4], after[:4])
	}
	// A rebuild with a live object reports the leak and still works.
	if _, err := d.CreateBuffer(&gfx.BufferDesc{Label: "leak", Size: 64, Usage: gfx.BufferUniform}); err != nil {
		t.Fatal(err)
	}
	if err := d.Rebuild(); !errors.Is(err, gfx.ErrLeakedHandles) {
		t.Fatalf("Rebuild with a live buffer = %v, want ErrLeakedHandles", err)
	}
	draw(2)
	if err := d.Close(); err != nil {
		t.Fatal(err)
	}
	if debug {
		if errs := log.errors(); len(errs) != 0 {
			t.Fatalf("%d validation errors, first: %s", len(errs), errs[0])
		}
	}
	t.Logf("device rebuilt twice on %s (%s); the same pixels before and after", d.caps.Backend, d.caps.Adapter)
}

// adoptTexture lends an existing library texture to d's arena, for
// readback in tests.
func (d *Device) adoptTexture(t *gw.Texture, w, h uint32) (gfx.TextureID, error) {
	d.mu.Lock()
	defer d.mu.Unlock()
	return gfx.TextureID(d.textures.Insert(textureObj{t: t, w: w, h: h, format: gfx.FormatRGBA8Unorm, borrowed: true})), nil
}

func handleOf(id gfx.TextureID) core.Handle[textureObj] { return core.Handle[textureObj](id) }
