// Package window is the engine's window (§13 M1): a gogpu window that
// drives the App's frames and shows them.
//
// gogpu owns the loop on every desktop OS (S0): it calls an update callback
// on the main OS thread and a draw callback on its own render thread, and
// the main thread waits while the draw runs. [Plugin.Drive] forwards the
// first to [core.App.FrameUpdate] and the second to [core.App.FrameDraw],
// so the two halves never overlap.
//
// gogpu also owns the GPU device and the window's swapchain: it acquires
// each frame's image, reconfigures the surface after a resize or a DPI
// change, recreates a lost surface, and presents. The plugin hands the
// device and the image to the GPU backend through [gfx.Surface]; the
// backend (plugins/render/wgpu) adopts the device. The two plugins never
// import each other.
//
// Because the device exists only once gogpu's loop runs, Drive starts the
// App itself, in the first draw callback, and shuts it down before gogpu
// releases the device (see [core.FrameDriver]). Every GPU call the engine
// makes, Init and Shutdown included, is on gogpu's render thread.
//
// App states (§3): the plugin reports AppUnfocused when the window loses
// focus, AppOccluded while the window is minimized (a zero-size client
// area, or the window reported minimized where the plugin can ask the OS:
// Windows), and AppSuspended when gogpu reports a suspend (mobile only).
// While nothing is drawn the update callback sleeps for the rest of one
// tick, so a minimized window does not spin.
package window

import (
	"context"
	"errors"
	"fmt"
	"image"
	"log/slog"
	"runtime"
	"sync"
	"sync/atomic"
	"time"

	"github.com/gogpu/gpucontext"
	"github.com/gogpu/gputypes"
	gw "github.com/trogonengine/gpu"
	gogpu "github.com/trogonengine/platform"
	gpuapi "github.com/trogonengine/platform/gpu/types"

	"github.com/trogonengine/core"
	"github.com/trogonengine/core/contracts/gfx"
	"github.com/trogonengine/core/contracts/perf"
	"github.com/trogonengine/core/contracts/platform"
	"github.com/trogonengine/render/internal/gpulimits"
	"github.com/trogonengine/render/internal/gpupolicy"
)

// Config configures the window.
type Config struct {
	// TextInput forwards committed text separately from key bindings.
	TextInput bool
	Title     string
	// AppID names the application to the desktop: the Wayland app ID and
	// the X11 WM_CLASS. Use the reverse-DNS ID the desktop entry is named
	// after, so the shell shows its name and icon for the window. Empty
	// keeps gogpu's default.
	AppID string
	// Width and Height are the client area in logical units. Zero means
	// 960 by 540.
	Width, Height int
	// Fixed makes the window not resizable. The default is resizable.
	Fixed bool
	// NoFocus leaves the keyboard focus with the program that has it, until
	// the player clicks the window. Wayland decides about the focus itself,
	// so it has no effect there.
	NoFocus bool
	// NeedsDraw selects on-demand presentation when non-nil. The host
	// still pumps updates for safe-point jobs and watchdogs. This callback
	// runs after FrameUpdate, before gogpu decides whether to draw.
	NeedsDraw func() bool
	// RedrawOnChange asks the renderer whether a published scene needs
	// presentation. NeedsDraw still wakes frames for UI and custom draws.
	RedrawOnChange bool
	// OnCloseRequest handles a user request to close the primary window.
	// Return false to keep it open. For an asynchronous confirmation,
	// signal the app, return false, then call core.App.RequestQuit after
	// approval. The platform may invoke this on its event thread. Forced
	// window destruction and display loss cannot be canceled.
	OnCloseRequest func() bool
	// NoVSync turns vertical sync off.
	NoVSync bool
	// SwapchainPacing avoids a second compositor wait for continuous GPU
	// rendering. With VSync off an explicit cap is enforced after encoding,
	// close to presentation, so variations in scene cost do not shift it.
	SwapchainPacing bool
	// PreferCanvasFormat permits RGBA8 or BGRA8 on WebGPU. Leave disabled
	// for DrawFrame overlays, which require BGRA8.
	PreferCanvasFormat bool
	// ScRGB requires a Vulkan surface with linear extended sRGB support.
	ScRGB bool
	// HDR10 requires Vulkan RGB10A2 with BT.2020 primaries and the PQ transfer function.
	HDR10 bool
	// LowPower asks gogpu for the power-saving adapter (an integrated
	// GPU). The default is the high-performance one, so a hybrid laptop
	// draws on its discrete GPU (§15.12). The GOGPU_POWER_PREFERENCE
	// environment variable, when set, wins over both.
	LowPower bool
	// MaxFPS caps the frame rate with a [core.FrameLimiter], which sleeps
	// most of each wait and spins the rest. Zero means no cap. It is meant
	// for NoVSync, where nothing else paces the loop; with vsync the
	// display paces it and the cap only matters if it is below the
	// refresh rate. Continuous browser windows honor the cap by skipping
	// early animation callbacks instead of sleeping inside them.
	MaxFPS int
	// NoFallback turns off the fallback to gogpu's software driver when
	// the window gets no usable GPU adapter, including a blocked driver
	// or a device below the renderer's baseline. A graphics API forced through
	// GOGPU_GRAPHICS_API never falls back.
	NoFallback bool
	// Blocklist lists drivers the window refuses (§15.12). Nil means
	// [gfx.DefaultBlocklist]; IgnoreBlocklist turns the check off.
	Blocklist       []gfx.DriverRule
	IgnoreBlocklist bool
	// Logger receives the plugin's messages. Nil means slog.Default().
	Logger *slog.Logger
}

// Stats are the window's counters, for logs and tests.
type Stats struct {
	Updates, Draws uint64 // FrameUpdate and FrameDraw calls
	// Images counts draw halves that got a swapchain image; NoImage counts
	// those that asked for one and got none (minimized, or the surface
	// being recreated).
	Images, NoImage uint64
	// Sleeps counts update callbacks that slept because nothing was drawn.
	Sleeps        uint64
	SurfaceLosses uint64 // surface-loss episodes gogpu reported and recovered from
	// UnknownKeys counts key events whose key has no HID code here.
	UnknownKeys uint64
	// EventsOnUpdateThread and EventsOffUpdateThread count window events
	// (keys, mouse, scroll, focus, resize) by whether gogpu delivered them
	// on the OS thread that runs the update callback (§3 frame driver,
	// §5.2). Events before the first update are not counted.
	EventsOnUpdateThread, EventsOffUpdateThread uint64
	// States counts the reported changes into each app state, indexed by
	// core.AppState.
	States [4]uint64
	State  core.AppState
	// Surface is the size of the last swapchain image, in pixels.
	SurfaceW, SurfaceH uint32
	Scale              float64
	// Presents counts presented images whose present call has returned.
	// LastPresent is when the last one returned: gogpu presents after the
	// draw callback, so this is read at the start of the next update
	// callback, before any frame limiter and before the frame's update
	// work. LastAcquire is when that frame's swapchain image was acquired.
	// With VSync one of the two blocks until the display takes an image,
	// so their intervals show presentation pacing without the jitter of
	// the update loop's own work.
	Presents                 uint64
	LastPresent, LastAcquire time.Time
	// LastDraw marks the end of that draw callback, including any FPS cap.
	// LastPresent - LastDraw also includes the event loop before the next update.
	LastDraw time.Time
}

// Plugin provides [platform.CapWindow] and [gfx.CapSurface], and drives the
// App's frames ([Plugin.Drive]).
type Plugin struct {
	core.BasePlugin
	cfg Config
	log *slog.Logger
	gc  gogpu.Config
	gp  *gogpu.App
	// fellBack is why the window reopened with the software driver, or
	// nil. Written by Drive between runs of gogpu's loop.
	fellBack error

	maxFPS atomic.Int32
	vsync  atomic.Bool

	display      displayHost
	monitors     atomic.Pointer[[]gogpu.Monitor]
	fullscreenOn string          // main thread only
	pacer        pacer           // main thread only
	periods      []time.Duration // pace's scratch
	native       nativeWindow    // OS queries gogpu does not offer (main thread only)
	// updateThread is the OS thread of the last update callback; 0 before
	// the first.
	updateThread atomic.Int64

	dc           *gogpu.Context // the draw callback's context; render thread, during FrameDraw only
	panel        *gogpu.Texture
	panelImage   *image.RGBA
	panelScratch []byte // draw thread only, retained across partial uploads

	mu    sync.Mutex // guards stats
	stats Stats

	minimized   atomic.Bool // the latest minimized state, from the main thread
	asked       bool        // the current draw asked for an image (render thread)
	gotImage    bool        // ... and got one
	suspended   atomic.Bool
	pointerMode atomic.Uint32 // cursorFree, cursorFallback or cursorLocked
	loseNow     atomic.Bool   // SimulateDeviceLoss: end the run on the next update
	simLost     error         // set when SimulateDeviceLoss ended the run (main thread)

	// drew: a draw half presented an image since the last update half.
	// lastDraw: when gogpu last called the draw callback, in Unix
	// nanoseconds; 0 before the first.
	drew     atomic.Bool
	lastDraw atomic.Int64
	// acquired: when the current or last draw got its swapchain image, in
	// Unix nanoseconds (render thread writes, update thread reads).
	acquired atomic.Int64

	drops fileDrops // OS file drags and drops
}

// hiddenAfter is how long gogpu may go without calling the draw callback
// before the window counts as occluded. On Wayland nothing says a window
// is minimized or covered: the compositor stops sending frame callbacks,
// and gogpu stops drawing until the next one. Elsewhere gogpu calls the
// draw callback on every pass of its loop.
const hiddenAfter = 250 * time.Millisecond

var (
	_ platform.Window  = (*Plugin)(nil)
	_ gfx.Surface      = (*Plugin)(nil)
	_ core.FrameDriver = (*Plugin)(nil)
)

// powerPreference is the adapter preference to ask gogpu for: env, from
// GOGPU_POWER_PREFERENCE, when it is set, else high performance unless
// lowPower.
func powerPreference(lowPower bool, env gputypes.PowerPreference) gputypes.PowerPreference {
	switch {
	case env != gputypes.PowerPreferenceNone:
		return env
	case lowPower:
		return gputypes.PowerPreferenceLowPower
	}
	return gputypes.PowerPreferenceHighPerformance
}

// New returns a window plugin. The window opens when Drive runs.
func New(cfg Config) *Plugin {
	if cfg.Width <= 0 || cfg.Height <= 0 {
		cfg.Width, cfg.Height = 960, 540
	}
	if cfg.Title == "" {
		cfg.Title = "god3"
	}
	log := cfg.Logger
	if log == nil {
		log = slog.Default()
	}
	gc := gogpu.DefaultConfig().
		WithTitle(cfg.Title).
		WithAppID(cfg.AppID).
		WithNoFocus(cfg.NoFocus).
		WithSize(cfg.Width, cfg.Height).
		WithResizable(!cfg.Fixed).
		WithVSync(!cfg.NoVSync).
		WithOptionalFeatures(gpupolicy.OptionalFeatures | optionalRayQueries).
		WithContinuousRender(!cfg.onDemand())
	gc.SwapchainPacing = cfg.SwapchainPacing
	gc.PreferCanvasFormat = cfg.PreferCanvasFormat
	if cfg.ScRGB || cfg.HDR10 {
		gc = gc.WithGraphicsAPI(gpuapi.GraphicsAPIVulkan)
		gc.ScRGB, gc.HDR10 = cfg.ScRGB, cfg.HDR10
		cfg.NoFallback = true
	}
	gc = gc.WithPowerPreference(powerPreference(cfg.LowPower, gc.PowerPreference))
	p := &Plugin{cfg: cfg, log: log, gc: gc, gp: gogpu.NewApp(gc)}
	p.display = p.gp
	p.vsync.Store(!cfg.NoVSync)
	p.SetMaxFPS(cfg.MaxFPS)
	return p
}

// SetMaxFPS changes [Config.MaxFPS] from the next frame on. Zero or less
// removes the cap. It may be called from any goroutine.
func (p *Plugin) SetMaxFPS(fps int) { p.maxFPS.Store(int32(min(max(fps, 0), 1000))) }

// MaxFPS returns the cap, or zero for none.
func (p *Plugin) MaxFPS() int { return int(p.maxFPS.Load()) }

// ID implements [core.Plugin].
func (*Plugin) ID() string { return "window" }

// Provides implements [core.Plugin].
func (*Plugin) Provides() []core.Capability {
	return []core.Capability{platform.CapWindow, gfx.CapSurface}
}

// Init stores the window as the [platform.Window] and [gfx.Surface]
// resources.
func (p *Plugin) Init(app *core.App) error {
	// With vsync the frame deltas follow the display: snap them, so that a
	// refresh rate a hair off the tick rate does not judder (see
	// core.Clock). A composition root that set its own tolerance keeps it.
	if !p.cfg.NoVSync && app.Clock().Snap() == 0 {
		app.Clock().SetSnap(core.DefaultSnap)
	}
	app.SetResource[platform.Window](p)
	app.SetResource[gfx.Surface](p)
	return p.startDisplay(app)
}

// Shutdown removes the resources. The window itself closes when Drive
// returns.
func (p *Plugin) Shutdown(app *core.App) error {
	if p.panel != nil {
		p.panel.Destroy()
		p.panel = nil
		p.panelImage = nil
		p.panelScratch = nil
	}
	app.RemoveResource[gfx.Surface]()
	app.RemoveResource[platform.Window]()
	return nil
}

// Stats returns the window's counters.
func (p *Plugin) Stats() Stats {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.stats
}

func (p *Plugin) count(f func(*Stats)) {
	p.mu.Lock()
	f(&p.stats)
	p.mu.Unlock()
}

// Host implements [gfx.Surface]: gogpu's device provider (a
// gpucontext.DeviceProvider), or nil before the loop runs.
func (p *Plugin) Host() any {
	if prov := p.gp.GPUContextProvider(); prov != nil {
		return prov
	}
	return nil
}

// Frame implements [gfx.Surface]. It acquires the swapchain image of the
// frame being drawn; it has none outside the draw half.
func (p *Plugin) Frame() (any, uint32, uint32, bool) {
	dc := p.dc
	if dc == nil {
		return nil, 0, 0, false
	}
	p.asked = true
	view := dc.SurfaceView()
	if view == nil {
		return nil, 0, 0, false
	}
	w, h := dc.SurfaceSize()
	if w == 0 || h == 0 {
		return nil, 0, 0, false
	}
	if !p.gotImage {
		p.acquired.Store(time.Now().UnixNano())
	}
	p.gotImage = true
	return view, w, h, true
}

// Size implements [platform.Window].
func (p *Plugin) Size() (int, int) { return p.gp.Size() }

// FramebufferSize implements [platform.Window]. It is 0 by 0 while the
// window is known to be minimized.
func (p *Plugin) FramebufferSize() (int, int) {
	if p.minimized.Load() {
		return 0, 0
	}
	return p.gp.PhysicalSize()
}

// ScaleFactor implements [platform.Window].
func (p *Plugin) ScaleFactor() float64 { return p.gp.ScaleFactor() }

// Focused implements [platform.Window].
func (p *Plugin) Focused() bool { return p.gp.HasFocus() }

// RequestSize implements [platform.Window].
func (p *Plugin) RequestSize(w, h int) { p.gp.RequestSize(w, h) }

// Minimize implements [platform.Window]. gogpu v0.56 does not implement it
// on X11, so it does nothing there.
func (p *Plugin) Minimize() { p.gp.Minimize() }

// Restore restores a minimized window. gogpu has no call for it; on
// Windows the plugin asks the OS itself, elsewhere it does nothing and
// returns false.
func (p *Plugin) Restore() bool { return p.native.restore() }

// ToggleMaximize implements [platform.Window].
func (p *Plugin) ToggleMaximize() { p.gp.Maximize() }

// IsMaximized reports the current window manager state, including changes
// made outside the application.
func (p *Plugin) IsMaximized() bool { return p.gp.IsMaximized() }

// SetTitle implements [platform.Window].
func (p *Plugin) SetTitle(title string) { p.gp.SetTitle(title) }

// PointerLocked reports whether the backend acknowledged relative mode.
func (p *Plugin) PointerLocked() bool { return p.pointerMode.Load() == cursorLocked }

// SetPointerLocked implements [platform.Window] with gogpu's locked cursor
// mode. gogpu v0.56 locks on Windows, X11 and Wayland, and not on macOS.
func (p *Plugin) SetPointerLocked(on bool) {
	p.syncPointerWith(p.gp, on)
}

const (
	cursorFree uint32 = iota
	cursorFallback
	cursorLocked
)

type cursorHost interface {
	SetCursorMode(gpucontext.CursorMode)
	CursorMode() gpucontext.CursorMode
	SetCursor(gpucontext.CursorShape)
}

// A lock request can be declined. Keep accepting position differences
// until the backend reports relative motion, without reissuing a lock
// request every tick on a compositor without pointer constraints.
func (p *Plugin) syncPointerWith(host cursorHost, on bool) {
	old := p.pointerMode.Load()
	if !on {
		if old != cursorFree {
			host.SetCursorMode(gpucontext.CursorModeNormal)
			host.SetCursor(gpucontext.CursorDefault)
			p.pointerMode.Store(cursorFree)
		}
		return
	}
	if old == cursorFree {
		host.SetCursorMode(gpucontext.CursorModeLocked)
	}
	if host.CursorMode() == gpucontext.CursorModeLocked {
		p.pointerMode.Store(cursorLocked)
	} else if old != cursorFallback {
		host.SetCursor(gpucontext.CursorNone)
		p.pointerMode.Store(cursorFallback)
	}
}

// Close implements [platform.Window].
func (p *Plugin) Close() { p.gp.Close() }

// state returns the app state the window is in now. Main thread.
func (p *Plugin) state() core.AppState {
	fw, fh := p.gp.PhysicalSize()
	minimized := p.native.minimized() || fw <= 0 || fh <= 0
	p.minimized.Store(minimized)
	switch {
	case p.suspended.Load():
		return core.AppSuspended
	case minimized, !p.cfg.onDemand() && p.drawStale(time.Now()):
		return core.AppOccluded
	case !p.gp.HasFocus():
		return core.AppUnfocused
	}
	return core.AppActive
}

// drawStale reports whether gogpu has not called the draw callback for
// longer than hiddenAfter beyond any deliberate frame pacing.
func (p *Plugin) drawStale(now time.Time) bool {
	t := p.lastDraw.Load()
	timeout := hiddenAfter
	if fps := p.maxFPS.Load(); fps > 0 {
		timeout += time.Second / time.Duration(fps)
	}
	return t != 0 && now.Sub(time.Unix(0, t)) > timeout
}

// noteDraw records a call of the draw callback at t; presented says
// whether it presented an image.
func (p *Plugin) noteDraw(t time.Time, presented bool) {
	p.lastDraw.Store(t.UnixNano())
	if presented {
		p.drew.Store(true)
	}
}

// idle reports, at the end of an update half, whether nothing will pace
// the loop: the app is not rendering, or no draw presented an image since
// the previous update (gogpu skipped the draw callback, or it presented
// nothing). It consumes the draw since the previous update.
func (p *Plugin) idle(rendering bool) bool {
	return !p.drew.Swap(false) || !rendering
}

// On a continuous surface, start the limiter at the first draw. Starting
// it before the first update charges loading and idle time to the next
// presentation and can send the first few frames to the GPU in a burst.
// A later missing draw means the compositor may be withholding images.
func (p *Plugin) limitAtDraw(first bool) bool {
	return p.cfg.SwapchainPacing && !p.VSync() && !p.cfg.onDemand() && (first || p.drew.Load())
}

// Drive opens the window, runs gogpu's loop and drives app's frames until
// the window closes, app asks to quit, ctx is done, or a frame half fails.
//
// Unlike the other drivers, it takes an App that has not been started:
// gogpu creates the GPU device inside its loop, so Drive calls app.Start
// in the first draw callback, once the device exists, and app.Shutdown in
// gogpu's close callback, before the device is released. It returns the
// first error among the frame halves, Start, Shutdown and gogpu's own (a
// lost device ends gogpu's run), or ctx's error.
//
// Drive must be called on the main goroutine, locked to the main OS thread
// (macOS requires it; call runtime.LockOSThread in an init function).
func (p *Plugin) Drive(ctx context.Context, app *core.App) error {
	for {
		fallBack, err := p.run(ctx, app)
		if fallBack == nil {
			return err
		}
		// Nothing has started: open the window again on the CPU.
		p.log.Warn("window: no usable GPU adapter; opening the window again with the software driver", "reason", fallBack)
		p.fellBack = fallBack
		p.gc = p.gc.WithGraphicsAPI(gpuapi.GraphicsAPISoftware)
		p.gp = gogpu.NewApp(p.gc)
		p.gp.SetVSync(p.vsync.Load())
		p.display = p.gp
	}
}

// FellBack is why the window draws with gogpu's software driver instead of
// a GPU, or nil when it does not (or has not opened yet).
func (p *Plugin) FellBack() error { return p.fellBack }

// canFallBack reports whether a window with no usable adapter may open
// again with the software driver.
func (p *Plugin) canFallBack() bool {
	return !p.cfg.NoFallback && p.gc.GraphicsAPI == gpuapi.GraphicsAPIAuto
}

// checkAdapter runs before app.Start, while the window can still reopen
// on software. The adapter may support more than the device was granted.
func (p *Plugin) checkAdapter() error {
	prov := p.gp.GPUContextProvider()
	if prov == nil {
		return fmt.Errorf("%w: no window device provider", gfx.ErrNoAdapter)
	}
	ad := gw.AdapterFromHandle(prov.Adapter())
	dev := gw.DeviceFromHandle(prov.Device())
	if ad == nil || dev == nil {
		return fmt.Errorf("%w: no window adapter or device", gfx.ErrNoAdapter)
	}
	return p.preflight(ad.Info(), dev.Limits())
}

func (p *Plugin) preflight(info gputypes.AdapterInfo, granted gputypes.Limits) error {
	if !p.cfg.IgnoreBlocklist {
		rules := p.cfg.Blocklist
		if rules == nil {
			rules = gfx.DefaultBlocklist()
		}
		if err := blocked(rules, info); err != nil {
			return err
		}
	}
	return gpulimits.CheckBaseline(info.Name, gpulimits.FromLimits(granted))
}

// blocked returns an error wrapping [gfx.ErrBlocked] and
// [gfx.ErrNoAdapter] when info's driver matches one of rules.
func blocked(rules []gfx.DriverRule, info gputypes.AdapterInfo) error {
	c := gfx.Caps{
		Backend:  backendOf(info.Backend),
		Adapter:  info.Name,
		Driver:   info.DriverInfo,
		VendorID: info.VendorID,
		DeviceID: info.DeviceID,
	}
	if r, ok := gfx.CheckDriver(rules, c); ok {
		return fmt.Errorf("%w: %w: %s %q, driver %q: %s", gfx.ErrNoAdapter, gfx.ErrBlocked, c.Backend, c.Adapter, c.Driver, r.Reason)
	}
	return nil
}

func backendOf(b gputypes.Backend) gfx.Backend {
	switch b {
	case gputypes.BackendVulkan:
		return gfx.BackendVulkan
	case gputypes.BackendMetal:
		return gfx.BackendMetal
	case gputypes.BackendDX12:
		return gfx.BackendDX12
	case gputypes.BackendGL:
		return gfx.BackendGLES
	case gputypes.BackendSoftware:
		return gfx.BackendSoftware
	}
	return gfx.Backend(b.String())
}

// run runs gogpu's loop once. fallBack is set, and err nil, when the
// window got no usable adapter before the App started and may open again
// with the software driver.
func (p *Plugin) run(ctx context.Context, app *core.App) (fallBack, err error) {
	var (
		errMu    sync.Mutex
		firstErr error
		started  atomic.Bool
		begun    atomic.Bool // the App started at some point in this run
		last     time.Time
	)
	fail := func(err error) {
		errMu.Lock()
		if firstErr == nil {
			firstErr = err
		}
		errMu.Unlock()
		p.gp.Quit()
	}
	period := func() time.Duration { return time.Second / time.Duration(app.FrameConfig().TickRate) }
	var limit *core.FrameLimiter
	var limited int32
	var limitBeforePresent bool
	var browser browserPacer
	var skipDraw bool
	useRAF := runtime.GOOS == "js" && !p.cfg.onDemand()

	p.gp.OnSurfaceLost(func(err error) {
		p.count(func(s *Stats) { s.SurfaceLosses++ })
		p.log.Warn("window: surface lost; gogpu is recreating it", "err", err)
	})
	p.gp.OnDeviceLost(func(err error) {
		p.log.Error("window: GPU device lost; gogpu ends the run", "err", err)
	})
	var token *gogpu.AnimationToken
	defer func() {
		if token != nil {
			token.Stop()
		}
	}()
	p.bindInput(app.Input())
	p.bindDrops()
	p.gp.OnSuspended(func() { p.suspended.Store(true) })
	p.gp.OnResumed(func() { p.suspended.Store(false) })

	var packets *gfx.Packets
	var timing perf.InputPresenter
	var drawn core.InputStamp
	// The primary window is created inside Run. Install its veto before
	// the first update, independently of the shutdown callback below.
	onClose := p.cfg.OnCloseRequest
	p.gp.OnUpdate(func(float64) {
		p.updateThread.Store(threadID())
		if onClose != nil && p.gp.PrimaryWindow() != nil {
			p.gp.PrimaryWindow().SetOnClose(onClose)
			onClose = nil
		}
		// gogpu initializes the animation controller inside Run. Hold a token
		// for updates while idle, leaving presentation driven by invalidation.
		if p.cfg.onDemand() && token == nil {
			token = p.gp.StartAnimation()
		}
		if p.loseNow.Swap(false) {
			// SimulateDeviceLoss: end the run as gogpu does after a lost
			// device.
			p.log.Error("window: GPU device lost (simulated); ending the run")
			p.simLost = errors.New("window: device loss simulated by SimulateDeviceLoss")
			p.gp.Quit()
			return
		}
		if !started.Load() {
			return
		}
		now := time.Now()
		first := last.IsZero()
		// gogpu presents after OnDraw returns. The blocking render loop
		// has completed by this callback, before our own frame limiter.
		if p.drew.Load() {
			acquired := time.Unix(0, p.acquired.Load())
			drawnAt := time.Unix(0, p.lastDraw.Load())
			p.count(func(s *Stats) {
				s.Presents++
				s.LastPresent, s.LastAcquire, s.LastDraw = now, acquired, drawnAt
			})
		}
		if !drawn.At.IsZero() {
			if timing != nil {
				timing.RecordInputPresent(now.Sub(drawn.At))
			}
			drawn = core.InputStamp{}
		}
		if fps := p.maxFPS.Load(); fps != limited {
			limited, limit = fps, nil
			if fps > 0 && !useRAF {
				limit = core.NewFrameLimiter(time.Second / time.Duration(fps))
			}
		}
		limitBeforePresent = limit != nil && p.limitAtDraw(first)
		if limit != nil && !limitBeforePresent {
			limit.Wait()
			now = time.Now()
		}
		if err := ctx.Err(); err != nil {
			fail(err)
			return
		}
		if app.QuitRequested() {
			p.gp.Quit()
			return
		}
		if useRAF {
			skipDraw = !browser.ready(now, limited)
			if skipDraw {
				// Presentation above already consumed the previous draw.
				p.drew.Store(false)
				return
			}
		}
		p.native.find()
		st := p.state()
		if st != app.AppState() {
			_ = app.SetAppState(st) // a known state never fails
			p.count(func(s *Stats) { s.States[st]++ })
		}
		// App.Start can spend seconds loading assets. Leave that time
		// out of both the simulation and the display period estimate.
		var dt time.Duration
		if !first {
			dt = now.Sub(last)
		}
		last = now
		if err := app.FrameUpdate(p.pace(dt)); err != nil {
			fail(fmt.Errorf("window: FrameUpdate: %w", err))
			return
		}
		if p.cfg.onDemand() && app.Rendering() && p.requestFrame(app, packets) {
			p.gp.RequestRedraw()
		}
		p.count(func(s *Stats) { s.Updates++; s.State = st; s.Scale = p.gp.ScaleFactor() })
		// A first paced draw has no previous presentation to consume.
		// Otherwise idle updates must sleep to avoid spinning.
		if p.idle(app.Rendering()) && runtime.GOOS != "js" && !(first && limitBeforePresent) {
			if rest := period() - time.Since(now); rest > 0 {
				time.Sleep(rest)
				p.count(func(s *Stats) { s.Sleeps++ })
			}
		}
	})

	p.gp.OnDraw(func(dc *gogpu.Context) {
		if skipDraw {
			// Keep the current canvas image. No surface acquisition or
			// presentation, but the window is still receiving callbacks.
			p.noteDraw(time.Now(), false)
			return
		}
		defer func() { p.noteDraw(time.Now(), p.gotImage) }()
		if !started.Load() {
			errMu.Lock()
			quitting := fallBack != nil
			errMu.Unlock()
			if quitting {
				return
			}
			if err := p.checkAdapter(); err != nil {
				if p.canFallBack() {
					errMu.Lock()
					fallBack = err
					errMu.Unlock()
					p.gp.Quit()
					return
				}
				fail(fmt.Errorf("window: %w", err))
				return
			}
			begun.Store(true)
			if err := app.Start(); err != nil {
				fail(fmt.Errorf("window: start: %w", err))
				return
			}
			timing, _ = app.Resource[perf.InputPresenter]()
			packets, _ = app.Resource[*gfx.Packets]()
			started.Store(true)
			p.log.Info("window: started", "backend", dc.Backend(), "scale", dc.ScaleFactor())
			return
		}
		p.dc, p.asked, p.gotImage = dc, false, false
		err := app.FrameDraw()
		if err == nil && p.gotImage && drawn.At.IsZero() {
			tick := app.Time().Tick
			if packets != nil {
				if packet, ok := packets.Front(); ok {
					tick = packet.Tick
				} else {
					tick = 0
				}
			}
			drawn = app.Input().TakeStamp(tick)
		}
		p.dc = nil
		if err == nil && limitBeforePresent {
			limit.Wait()
		}
		w, h := dc.SurfaceSize()
		p.count(func(s *Stats) {
			s.Draws++
			switch {
			case p.gotImage:
				s.Images++
				s.SurfaceW, s.SurfaceH = w, h
			case p.asked:
				s.NoImage++
			}
		})
		if err != nil {
			fail(fmt.Errorf("window: FrameDraw: %w", err))
		}
	})

	var shutdownErr error
	p.gp.OnClose(func() {
		if started.Swap(false) {
			shutdownErr = app.Shutdown()
		}
	})

	runErr := p.gp.Run()
	errMu.Lock()
	defer errMu.Unlock()
	if !begun.Load() && p.canFallBack() {
		if fallBack != nil {
			return fallBack, nil
		}
		if errors.Is(runErr, gogpu.ErrNoGPU) {
			return runErr, nil
		}
	}
	if p.simLost != nil {
		runErr = errors.Join(runErr, fmt.Errorf("%w: %w", gogpu.ErrDeviceLost, p.simLost))
		p.simLost = nil
	}
	if errors.Is(runErr, gogpu.ErrDeviceLost) {
		// gogpu cannot continue after a lost device (decision 0020):
		// report it as gfx.ErrDeviceLost, for the caller to relaunch.
		runErr = fmt.Errorf("%w: %w", gfx.ErrDeviceLost, runErr)
	}
	if errors.Is(firstErr, context.Canceled) || errors.Is(firstErr, context.DeadlineExceeded) {
		return nil, errors.Join(firstErr, shutdownErr)
	}
	return nil, errors.Join(firstErr, runErr, shutdownErr)
}

// SimulateDeviceLoss ends the run on the next update as gogpu ends it
// after a lost device: Drive then returns an error wrapping
// [gfx.ErrDeviceLost], and the caller writes a crash report and relaunches
// (decision 0020). No public driver call loses a device on demand, and
// releasing gogpu's device under it crashes gogpu, so this is how the
// relaunch path is checked. Any goroutine may call it.
func (p *Plugin) SimulateDeviceLoss() { p.loseNow.Store(true) }

// ClipboardRead reads the system text selection on the update thread.
func (p *Plugin) ClipboardRead() (string, error) { return p.gp.ClipboardRead() }

// ClipboardWrite offers text to the system clipboard on the update thread.
func (p *Plugin) ClipboardWrite(s string) error { return p.gp.ClipboardWrite(s) }

func (c Config) onDemand() bool { return c.NeedsDraw != nil || c.RedrawOnChange }

func (p *Plugin) requestFrame(app *core.App, pk *gfx.Packets) bool {
	if p.cfg.NeedsDraw != nil && p.cfg.NeedsDraw() {
		return true
	}
	if !p.cfg.RedrawOnChange {
		return false
	}
	renderer, ok := app.Resource[gfx.Renderer]()
	if !ok || pk == nil {
		return true
	}
	gate, ok := renderer.(interface {
		NeedsFrame(*gfx.Packets) bool
		RedrawOnChange() bool
	})
	if !ok || !gate.RedrawOnChange() {
		return p.cfg.NeedsDraw == nil
	}
	return gate.NeedsFrame(pk)
}
