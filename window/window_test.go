package window

import (
	"errors"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/gogpu/gputypes"
	"github.com/trogonengine/core"
	"github.com/trogonengine/core/contracts/gfx"
	"github.com/trogonengine/core/contracts/platform"
	gpuapi "github.com/trogonengine/platform/gpu/types"
	"github.com/trogonengine/render/internal/gpupolicy"
)

// What the plugin reports before gogpu's loop runs: no device, no
// swapchain image, and the configured size. Opening a real window is the
// job of cmd/window in CI (render.yml).
func TestBeforeRun(t *testing.T) {
	p := New(Config{Width: 320, Height: 200})
	if !slices.Contains(p.Provides(), platform.CapWindow) || !slices.Contains(p.Provides(), gfx.CapSurface) {
		t.Fatalf("Provides = %v", p.Provides())
	}
	if p.IsMaximized() {
		t.Fatal("maximized before a window exists")
	}
	if h := p.Host(); h != nil {
		t.Fatalf("Host before Run = %v, want nil", h)
	}
	if _, _, _, ok := p.Frame(); ok {
		t.Fatal("Frame outside a draw returned an image")
	}
	if w, h := p.FramebufferSize(); w != 320 || h != 200 {
		t.Fatalf("FramebufferSize = %dx%d", w, h)
	}
	if st := p.state(); st != core.AppUnfocused {
		t.Fatalf("state before the window has focus = %s", st)
	}
	p.suspended.Store(true)
	if st := p.state(); st != core.AppSuspended {
		t.Fatalf("state while suspended = %s", st)
	}
}

func TestPluginResources(t *testing.T) {
	p := New(Config{})
	app := core.NewApp(p)
	if err := app.Start(); err != nil {
		t.Fatal(err)
	}
	if w, ok := app.Resource[platform.Window](); !ok || w != platform.Window(p) {
		t.Fatal("no platform.Window resource")
	}
	if s, ok := app.Resource[gfx.Surface](); !ok || s != gfx.Surface(p) {
		t.Fatal("no gfx.Surface resource")
	}
	if err := app.Shutdown(); err != nil {
		t.Fatal(err)
	}
	if app.HasResource[gfx.Surface]() {
		t.Fatal("gfx.Surface left after Shutdown")
	}
}

// An update is idle, and sleeps for the rest of a tick, unless a draw
// presented an image since the previous update. gogpu skips the draw
// callback while a Wayland compositor withholds frame callbacks (a
// minimized window); the loop must not spin then.
func TestIdleWithoutDraws(t *testing.T) {
	p := New(Config{})
	if !p.idle(true) {
		t.Fatal("not idle before any draw")
	}
	p.noteDraw(time.Now(), true)
	if p.idle(true) {
		t.Fatal("idle after a draw that presented")
	}
	if !p.idle(true) {
		t.Fatal("not idle when no draw came since the last update")
	}
	p.noteDraw(time.Now(), false)
	if !p.idle(true) {
		t.Fatal("not idle after a draw that presented nothing")
	}
	p.noteDraw(time.Now(), true)
	if !p.idle(false) {
		t.Fatal("not idle while the app does not render")
	}
}

// A window gogpu has not drawn for longer than hiddenAfter is occluded,
// and comes back when drawing resumes.
func TestOccludedWhenNotDrawn(t *testing.T) {
	p := New(Config{})
	if st := p.state(); st != core.AppUnfocused {
		t.Fatalf("before the first draw: %s", st)
	}
	p.noteDraw(time.Now().Add(-2*hiddenAfter), true)
	if st := p.state(); st != core.AppOccluded {
		t.Fatalf("not drawn for %s: %s, want occluded", 2*hiddenAfter, st)
	}
	p.noteDraw(time.Now(), true)
	if st := p.state(); st != core.AppUnfocused {
		t.Fatalf("drawn again: %s", st)
	}
}

// TestPowerPreference: the window asks for the high-performance adapter,
// so a hybrid laptop draws on its discrete GPU, unless Config.LowPower or
// GOGPU_POWER_PREFERENCE says otherwise (§15.12).
func TestPowerPreference(t *testing.T) {
	const (
		none = gputypes.PowerPreferenceNone
		low  = gputypes.PowerPreferenceLowPower
		high = gputypes.PowerPreferenceHighPerformance
	)
	for _, tc := range []struct {
		lowPower  bool
		env, want gputypes.PowerPreference
	}{
		{false, none, high},
		{true, none, low},
		{false, low, low},
		{true, high, high},
	} {
		if got := powerPreference(tc.lowPower, tc.env); got != tc.want {
			t.Errorf("powerPreference(%t, %v) = %v, want %v", tc.lowPower, tc.env, got, tc.want)
		}
	}
}

// TestWindowBlocklist: an adapter whose driver is on the blocklist is
// refused with an error the fallback recognizes, and the window falls back
// to the software driver only when the graphics API was left to gogpu.
func TestWindowBlocklist(t *testing.T) {
	nv := gputypes.AdapterInfo{Name: "NVIDIA GeForce RTX 3070 Ti", DriverInfo: "580.95.05", VendorID: 0x10de, Backend: gputypes.BackendVulkan}
	rules := []gfx.DriverRule{{Backend: gfx.BackendVulkan, VendorID: 0x10de, Below: "590", Reason: "test"}}
	err := blocked(rules, nv)
	if !errors.Is(err, gfx.ErrBlocked) || !errors.Is(err, gfx.ErrNoAdapter) {
		t.Fatalf("blocked = %v, want ErrBlocked and ErrNoAdapter", err)
	}
	if err := blocked([]gfx.DriverRule{{Backend: gfx.BackendDX12, VendorID: 0x10de}}, nv); err != nil {
		t.Fatalf("a DX12 rule blocked a Vulkan adapter: %v", err)
	}

	p := New(Config{})
	p.gc.GraphicsAPI = gpuapi.GraphicsAPIAuto
	if !p.canFallBack() {
		t.Error("an automatic graphics API cannot fall back")
	}
	p.gc.GraphicsAPI = gpuapi.GraphicsAPIVulkan
	if p.canFallBack() {
		t.Error("a forced graphics API (GOGPU_GRAPHICS_API) falls back")
	}
	p = New(Config{NoFallback: true})
	p.gc.GraphicsAPI = gpuapi.GraphicsAPIAuto
	if p.canFallBack() {
		t.Error("NoFallback falls back")
	}
}

func TestWindowRequestsRendererFeatures(t *testing.T) {
	want := gputypes.Features(gputypes.FeatureTimestampQuery) |
		gputypes.Features(gputypes.FeatureTextureCompressionBC) |
		gputypes.Features(gputypes.FeatureTextureCompressionETC2) |
		gputypes.Features(gputypes.FeatureTextureCompressionASTC) |
		gputypes.Features(gputypes.FeatureFloat32Filterable) |
		gputypes.Features(gputypes.FeatureIndirectFirstInstance) |
		gputypes.Features(gputypes.FeatureMultiDrawIndirect) | gpupolicy.NativeFeatures | optionalRayQueries
	if got := New(Config{}).gc.OptionalFeatures; got != want {
		t.Fatalf("window request = %#x, want %#x", got, want)
	}
}

func TestNoFocus(t *testing.T) {
	for _, no := range []bool{false, true} {
		if got := New(Config{NoFocus: no}).gc.NoFocus; got != no {
			t.Errorf("NoFocus %v reached the window as %v", no, got)
		}
	}
}

func TestWindowDevicePreflight(t *testing.T) {
	info := gputypes.AdapterInfo{Name: "test GPU", Backend: gputypes.BackendVulkan}
	limits := gputypes.DefaultLimits()
	limits.MaxNonSamplerBindings = 0 // extension, absent on some devices
	p := New(Config{})
	if err := p.preflight(info, limits); err != nil {
		t.Fatal(err)
	}
	if err := p.checkAdapter(); !errors.Is(err, gfx.ErrNoAdapter) {
		t.Fatalf("missing window device: %v", err)
	}

	limits.MaxBindGroups = 3
	limits.MinUniformBufferOffsetAlignment = 512
	for _, tc := range []struct {
		name              string
		api               gpuapi.GraphicsAPI
		disable, fallback bool
	}{
		{"auto", gpuapi.GraphicsAPIAuto, false, true},
		{"explicit", gpuapi.GraphicsAPIVulkan, false, false},
		{"strict", gpuapi.GraphicsAPIAuto, true, false},
		{"software", gpuapi.GraphicsAPISoftware, false, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			p := New(Config{NoFallback: tc.disable})
			p.gc.GraphicsAPI = tc.api
			err := p.preflight(info, limits)
			if !errors.Is(err, gfx.ErrUnsupported) || !strings.Contains(err.Error(), info.Name) ||
				!strings.Contains(err.Error(), "MaxBindGroups") || !strings.Contains(err.Error(), "MinUniformBufferOffsetAlignment") {
				t.Fatalf("missing device limit diagnostic: %v", err)
			}
			if p.canFallBack() != tc.fallback {
				t.Fatalf("canFallBack = %t", p.canFallBack())
			}
		})
	}
	p.cfg.Blocklist = []gfx.DriverRule{{Adapter: info.Name, Reason: "test"}}
	if err := p.preflight(info, limits); !errors.Is(err, gfx.ErrBlocked) {
		t.Fatalf("expected driver diagnostic first: %v", err)
	}
	p.cfg.IgnoreBlocklist = true
	if err := p.preflight(info, limits); !errors.Is(err, gfx.ErrUnsupported) {
		t.Fatalf("ignoring driver rule hid limit failure: %v", err)
	}
}

func TestFrameLimitDoesNotOcclude(t *testing.T) {
	p := New(Config{})
	p.maxFPS.Store(2)
	now := time.Now()
	p.noteDraw(now, true)
	if p.drawStale(now.Add(time.Second/2)) || !p.drawStale(now.Add(time.Second)) {
		t.Fatal("expected one frame period in addition to the stale draw timeout")
	}
}
