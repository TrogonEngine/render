package window_test

import (
	"context"
	"os"
	"runtime"
	"testing"
	"time"

	"github.com/trogonengine/core"
	"github.com/trogonengine/core/contracts/gfx"
	"github.com/trogonengine/render/wgpu"
	"github.com/trogonengine/render/window"
)

// Run with GOD3_GFX_BACKEND=vulkan under Xvfb or on a Vulkan desktop.
func TestVulkanWindowMatchesHeadless(t *testing.T) {
	if os.Getenv("GOD3_GFX_BACKEND") != "vulkan" || os.Getenv("DISPLAY") == "" {
		t.Skip("needs an X11 display and GOD3_GFX_BACKEND=vulkan")
	}
	runtime.LockOSThread()
	defer runtime.UnlockOSThread()
	t.Setenv("GOGPU_GRAPHICS_API", "vulkan")
	t.Setenv("GOGPU_POWER_PREFERENCE", "")
	headless, err := wgpu.Open(wgpu.Config{Backend: gfx.BackendVulkan})
	if err != nil {
		t.Fatal(err)
	}
	want := headless.Caps()
	if err := headless.Close(); err != nil {
		t.Fatal(err)
	}
	win := window.New(window.Config{Width: 128, Height: 128, NoFallback: true})
	device := wgpu.NewPlugin(wgpu.Config{})
	app := core.NewApp(win, device, quitAfterInit{})
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	if err := win.Drive(ctx, app); err != nil {
		t.Fatal(err)
	}
	if device.Device() == nil || !device.Device().Adopted() {
		t.Fatal("window did not supply its device")
	}
	got := device.Device().Caps()
	if got.Backend != gfx.BackendVulkan {
		t.Fatalf("unexpected backend %s", got.Backend)
	}
	if got.Adapter != want.Adapter || got.VendorID != want.VendorID || got.DeviceID != want.DeviceID {
		t.Skipf("different adapters: window %s, headless %s", got.Adapter, want.Adapter)
	}
	t.Logf("%s: window features %#x, headless features %#x", got.Adapter, got.Features, want.Features)
	if got.Features != want.Features || got.Limits != want.Limits {
		t.Fatalf("mismatched window and headless capabilities: %+v vs %+v", got, want)
	}
}

type quitAfterInit struct{ core.BasePlugin }

func (quitAfterInit) ID() string                  { return "quit-after-init" }
func (quitAfterInit) Requires() []core.Capability { return []core.Capability{gfx.CapDevice} }
func (quitAfterInit) Init(a *core.App) error {
	a.RequestQuit()
	return nil
}
