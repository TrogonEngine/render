// Package wgpu is the GPU backend on github.com/trogonengine/gpu, with no cgo.
//
// It implements [gfx.Device] on Vulkan, DX12, Metal, GLES and wgpu's
// software backend. Every gogpu type stops at this package (§1): the rest of
// the engine sees only contracts/gfx.
//
// What S0 found and this package follows:
//   - Vulkan uses the adapter limits. Other backends request the portable
//     baseline clamped to the adapter (Metal reports MaxNonSamplerBindings
//     as zero). Caps reports the limits and features the device granted.
//   - Storage-buffer bindings visible only to the fragment stage fail on
//     Metal, so they are widened to vertex and fragment.
//   - Texture-to-buffer copies use 256-byte aligned rows.
//   - The library does not skip redundant state changes, so Submit keeps a
//     state cache (decision 0024).
package wgpu

import (
	"errors"
	"fmt"
	"log/slog"
	"os"
	"slices"
	"sync"
	"sync/atomic"
	"time"

	"github.com/gogpu/gpucontext"
	"github.com/gogpu/gputypes"
	gw "github.com/trogonengine/gpu"

	"github.com/trogonengine/core"
	"github.com/trogonengine/core/contracts/gfx"
	"github.com/trogonengine/render/internal/gpulimits"
	"github.com/trogonengine/render/internal/gpupolicy"
)

// Config selects the backend and options of a device.
type Config struct {
	// Backend is one of software, vulkan, dx12, metal or gles. Empty means
	// the platform's primary backend (vulkan, dx12 or metal).
	Backend gfx.Backend
	// Debug turns on the backend's validation (Vulkan validation layers when
	// installed).
	Debug bool
	// Label names the device in driver messages.
	Label string
	// Logger receives the library's log output when Debug is set, and
	// the plugin's report of the adapter it chose; nil means
	// slog.Default() for that report.
	Logger *slog.Logger
	// LowPower asks for the power-saving adapter (an integrated GPU)
	// instead of the high-performance one, which is the default so a
	// hybrid laptop draws on its discrete GPU (§15.12).
	LowPower bool
	// NoFallback turns off the fallback to the software backend when
	// Backend is empty and the primary backend has no usable adapter
	// or grants limits below the renderer's baseline.
	NoFallback bool
	// Blocklist lists drivers Open refuses (§15.12): a matching adapter
	// counts as missing, so Open falls back to the software backend.
	// Nil means [gfx.DefaultBlocklist]; IgnoreBlocklist turns the check
	// off.
	Blocklist       []gfx.DriverRule
	IgnoreBlocklist bool
	// BaselineLimits asks for no more than [gfx.BaselineLimits] on every
	// backend. Vulkan otherwise grants all the adapter has. Tests use it
	// to check on a strong card that a scene runs on a weak one: the
	// device refuses what goes over. Optional features stay on.
	BaselineLimits bool
}

type (
	bufferObj struct {
		b     *gw.Buffer
		size  uint64
		label string
		tag   gfx.MemoryTag
	}
	textureObj struct {
		t *gw.Texture
		// view is the default view: the attachment of a single-layer,
		// single-mip target. sampled is the view shaders sample, with the
		// texture's dimension (depth aspect for depth formats).
		view, sampled *gw.TextureView
		// atts are attachment views of one layer and mip, made on first
		// use: index layer*mips+mip.
		atts                  []*gw.TextureView
		w, h                  uint32
		layers, mips, samples uint32
		format                gfx.TextureFormat
		label                 string
		bytes                 uint64
		tag                   gfx.MemoryTag
		borrowed              bool // the window library's swapchain image: never released here
	}
	samplerObj struct{ s *gw.Sampler }
	shaderObj  struct{ m *gw.ShaderModule }
	layoutObj  struct {
		l       *gw.BindGroupLayout
		entries []gfx.BindingLayout
	}
	pipelineObj struct {
		p      *gw.RenderPipeline  // a render pipeline, or
		cp     *gw.ComputePipeline // a compute pipeline
		layout *gw.PipelineLayout
	}
	bindGroupObj struct {
		g    *gw.BindGroup
		rays raySceneRef
	}
)

type inflightCB struct {
	cb  *gw.CommandBuffer
	idx gfx.SubmissionIndex
}

// Device implements [gfx.Device] on gogpu/wgpu.
type Device struct {
	inst  *gw.Instance
	ad    *gw.Adapter
	dev   *gw.Device
	queue *gw.Queue
	caps  gfx.Caps

	// devDesc is what Open requested, so Rebuild can request it again.
	devDesc gw.DeviceDescriptor
	// adopted is set for a device the window library created and owns
	// (Adopt): Close and Rebuild leave it alone.
	adopted bool
	// Read once for both Open and Adopt so background jobs and rebuilds
	// keep using the same built-in shader policy.
	crossSPIRV  bool
	shadersDisk shaderDisk
	// fellBack is why Open did not use the primary backend, or nil.
	fellBack error
	surface  gfx.Surface
	surfFmt  gfx.TextureFormat
	surfTex  uint64 // arena handle of the borrowed swapchain image; 0 if none

	mu         sync.Mutex // guards the arenas, closed and stats
	closed     bool
	buffers    core.Arena[bufferObj]
	textures   core.Arena[textureObj]
	shaders    core.Arena[shaderObj]
	layouts    core.Arena[layoutObj]
	pipelines  core.Arena[pipelineObj]
	bindGroups core.Arena[bindGroupObj]
	samplers   core.Arena[samplerObj]
	stats      gfx.DeviceStats
	uploaded   atomic.Uint64
	waited     atomic.Int64
	heap       heapReport

	// Render-thread state, used by Submit, Wait and ReadTexture.
	cbs      []inflightCB
	passDesc gw.RenderPassDescriptor
	colorAtt [1]gw.RenderPassColorAttachment
	depthAtt gw.RenderPassDepthStencilAttachment
	state    stateCache
}

var (
	_ gfx.Device        = (*Device)(nil)
	_ gfx.SurfaceDevice = (*Device)(nil)
)

// Open creates a device with no window and no surface, on the
// high-performance adapter unless cfg.LowPower is set. With cfg.Backend
// empty it tries the platform's primary backend, then, unless
// cfg.NoFallback is set, the software backend if the primary lacks a
// usable adapter or grants limits below the renderer's baseline.
// [Device.FellBack] reports why the primary one failed. Open wraps
// [gfx.ErrNoAdapter] for a missing adapter, [gfx.ErrUnsupported] for
// insufficient limits and [gfx.ErrUnknownBackend] for an unknown backend.
func Open(cfg Config) (*Device, error) {
	if cfg.Backend != "" {
		return open(cfg)
	}
	return openChain(cfg, PrimaryBackend())
}

// openChain opens primary, then the software backend if primary has no
// usable adapter and cfg allows the fallback.
func openChain(cfg Config, primary gfx.Backend) (*Device, error) {
	cfg.Backend = primary
	d, err := open(cfg)
	if err == nil {
		return d, nil
	}
	return softwareFallback(cfg, err)
}

// A device below the core limits is unusable even if the adapter exists.
// Only automatic backend selection reaches this path.
func softwareFallback(cfg Config, err error) (*Device, error) {
	if cfg.NoFallback || cfg.Backend == gfx.BackendSoftware ||
		(!errors.Is(err, gfx.ErrNoAdapter) && !errors.Is(err, gfx.ErrUnsupported)) {
		return nil, err
	}
	cfg.Backend = gfx.BackendSoftware
	sd, serr := open(cfg)
	if serr != nil {
		return nil, errors.Join(err, serr)
	}
	sd.fellBack = err
	return sd, nil
}

// FellBack returns why Open did not use the primary backend, or nil when
// it did (or the backend was chosen in Config).
func (d *Device) FellBack() error { return d.fellBack }

// On Vulkan use the baseline as a minimum, unless the caller asked for the
// baseline alone. Match the limits available to a window on the same
// adapter. Keep the portable request on other backends until their higher
// limits have been validated.
func requestedLimits(backend gfx.Backend, available gfx.Limits, baseline bool) (gfx.Limits, []gfx.LimitChange) {
	limits, clamped := gfx.ClampLimits(gfx.BaselineLimits(), available)
	if backend == gfx.BackendVulkan && !baseline {
		limits = available
	}
	return limits, clamped
}

func open(cfg Config) (*Device, error) {
	mask, err := backendMask(cfg.Backend)
	if err != nil {
		return nil, err
	}
	var flags gputypes.InstanceFlags
	if cfg.Debug {
		flags = gputypes.InstanceFlagsDebug
		if cfg.Logger != nil {
			gw.SetLogger(cfg.Logger)
		}
	}
	inst, err := gw.CreateInstance(&gw.InstanceDescriptor{Backends: mask, Flags: flags})
	if err != nil {
		return nil, fmt.Errorf("%w: %s: create instance: %v", gfx.ErrNoAdapter, cfg.Backend, err)
	}
	// No CompatibleSurface: this is the headless path.
	power := gputypes.PowerPreferenceHighPerformance
	if cfg.LowPower {
		power = gputypes.PowerPreferenceLowPower
	}
	ad, err := inst.RequestAdapter(&gw.RequestAdapterOptions{PowerPreference: power})
	if err != nil {
		inst.Release()
		return nil, fmt.Errorf("%w: %s: %v", gfx.ErrNoAdapter, cfg.Backend, err)
	}
	info := ad.Info()
	if err := checkDriver(cfg, adapterCaps(cfg.Backend, info)); err != nil {
		ad.Release()
		inst.Release()
		return nil, err
	}

	limits, clamped := requestedLimits(cfg.Backend, gpulimits.FromLimits(ad.Limits()), cfg.BaselineLimits)
	if err := gpulimits.CheckBaseline(info.Name, limits); err != nil {
		ad.Release()
		inst.Release()
		return nil, err
	}
	features := ad.Features() & gpupolicy.OptionalFeatures
	label := cfg.Label
	if label == "" {
		label = "god3-" + string(cfg.Backend)
	}
	desc := gw.DeviceDescriptor{
		Label:            label,
		RequiredFeatures: features,
		RequiredLimits:   toLimits(limits),
	}
	base := desc
	requestRayQueries(&desc, cfg.Backend, ad)
	dev, err := requestWithFallback(ad.RequestDevice, &desc, base)
	if err != nil {
		ad.Release()
		inst.Release()
		return nil, fmt.Errorf("wgpu: %s: request device: %w", cfg.Backend, err)
	}
	granted := gpulimits.FromLimits(dev.Limits())
	if err := gpulimits.CheckBaseline(info.Name, granted); err != nil {
		dev.Release()
		ad.Release()
		inst.Release()
		return nil, err
	}
	d := &Device{inst: inst, ad: ad, dev: dev, queue: dev.Queue(), devDesc: desc}
	d.caps = adapterCaps(cfg.Backend, info)
	d.caps.Limits, d.caps.Clamped, d.caps.Features = granted, clamped, grantedFeatures(dev)
	d.caps.MaxBindlessTextures = dev.MaxBindingArrayTextures()
	d.crossSPIRV = crossSPIRVEnabled(d.caps.Backend)
	if d.caps.Backend == gfx.BackendVulkan || d.crossSPIRV {
		d.shadersDisk.dir = shaderDirectory(d.caps, d.surfFmt)
	}
	d.passDesc.ColorAttachments = d.colorAtt[:]
	return d, nil
}

// The direct DXIL compiler is a separate GPU experiment. Leave its
// shader source unchanged when a caller has opted into it.
func crossSPIRVEnabled(backend gfx.Backend) bool {
	return os.Getenv("TROGON_CROSS_SPIRV") == "1" &&
		(backend == gfx.BackendMetal || backend == gfx.BackendDX12 && os.Getenv("GOGPU_DX12_DXIL") != "1")
}

// A driver can advertise ray queries but still reject the extra limits.
// Remember which descriptor actually worked, including for rebuilds.
func requestWithFallback(request func(*gw.DeviceDescriptor) (*gw.Device, error), desc *gw.DeviceDescriptor, base gw.DeviceDescriptor) (*gw.Device, error) {
	dev, err := request(desc)
	if err == nil || desc.RequiredFeatures == base.RequiredFeatures {
		return dev, err
	}
	dev, err = request(&base)
	if err == nil {
		*desc = base
	}
	return dev, err
}

// adapterCaps is the part of Caps the adapter alone describes.
func adapterCaps(b gfx.Backend, info gputypes.AdapterInfo) gfx.Caps {
	return gfx.Caps{
		Backend:    b,
		DeviceType: deviceType(info.DeviceType),
		Adapter:    info.Name,
		Driver:     info.DriverInfo,
		VendorID:   info.VendorID,
		DeviceID:   info.DeviceID,
	}
}

// checkDriver returns an error wrapping [gfx.ErrBlocked] and
// [gfx.ErrNoAdapter] when c's driver is on cfg's blocklist.
func checkDriver(cfg Config, c gfx.Caps) error {
	if cfg.IgnoreBlocklist {
		return nil
	}
	rules := cfg.Blocklist
	if rules == nil {
		rules = gfx.DefaultBlocklist()
	}
	if r, ok := gfx.CheckDriver(rules, c); ok {
		return fmt.Errorf("%w: %w: %s %q, driver %q: %s", gfx.ErrNoAdapter, gfx.ErrBlocked, c.Backend, c.Adapter, c.Driver, r.Reason)
	}
	return nil
}

// PrimaryBackend returns the backend players use on this OS: Vulkan on
// Linux, DX12 on Windows, Metal on macOS.
func PrimaryBackend() gfx.Backend { return primaryBackend }

func backendMask(b gfx.Backend) (gputypes.Backends, error) {
	switch b {
	case gfx.BackendSoftware:
		return gputypes.BackendsSoftware, nil
	case gfx.BackendVulkan:
		return gputypes.BackendsVulkan, nil
	case gfx.BackendDX12:
		return gputypes.BackendsDX12, nil
	case gfx.BackendMetal:
		return gputypes.BackendsMetal, nil
	case gfx.BackendGLES:
		return gputypes.BackendsGL, nil
	}
	return 0, fmt.Errorf("%w: %q (want software, vulkan, dx12, metal or gles)", gfx.ErrUnknownBackend, b)
}

// Caps implements [gfx.Device].
func (d *Device) Caps() gfx.Caps {
	c := d.caps
	c.Clamped = append([]gfx.LimitChange(nil), d.caps.Clamped...)
	return c
}

// ErrNotAdopted reports that a gfx.Surface resource holds no GPU device
// this backend understands.
const ErrNotAdopted gfx.Error = "wgpu: the window's surface has no gogpu device to adopt"

// Adopt wraps the GPU device the window library created for s (§1: gogpu
// owns the device and the swapchain) instead of opening a new one. The
// device can draw into the window through [Device.AcquireSurface]. Close
// frees what this package created and leaves the library's device alone;
// the library releases it after the App has shut down.
//
// The library chose the limits and features; Caps reports the device's
// own. It returns an error wrapping [ErrNotAdopted] when s.Host is not a
// gogpu device provider.
func Adopt(s gfx.Surface) (*Device, error) {
	prov, ok := s.Host().(gpucontext.DeviceProvider)
	if !ok || prov == nil {
		return nil, fmt.Errorf("%w (host is %T)", ErrNotAdopted, s.Host())
	}
	dev := gw.DeviceFromHandle(prov.Device())
	ad := gw.AdapterFromHandle(prov.Adapter())
	if dev == nil || ad == nil {
		return nil, fmt.Errorf("%w: no device or adapter yet", ErrNotAdopted)
	}
	format, err := fromTextureFormat(prov.SurfaceFormat())
	if err != nil {
		return nil, fmt.Errorf("wgpu: surface format: %w", err)
	}
	info := ad.Info()
	d := &Device{ad: ad, dev: dev, queue: dev.Queue(), adopted: true, surface: s, surfFmt: format}
	d.caps = adapterCaps(backendName(info.Backend), info)
	d.caps.Limits, d.caps.Features = gpulimits.FromLimits(dev.Limits()), grantedFeatures(dev)
	d.caps.MaxBindlessTextures = dev.MaxBindingArrayTextures()
	if err := gpulimits.CheckBaseline(d.caps.Adapter, d.caps.Limits); err != nil {
		return nil, err
	}
	d.crossSPIRV = crossSPIRVEnabled(d.caps.Backend)
	if d.caps.Backend == gfx.BackendVulkan || d.crossSPIRV {
		d.shadersDisk.dir = shaderDirectory(d.caps, d.surfFmt)
	}
	d.passDesc.ColorAttachments = d.colorAtt[:]
	return d, nil
}

// Adopted reports whether the device belongs to the window library.
func (d *Device) Adopted() bool { return d.adopted }

// SurfaceFormat implements [gfx.SurfaceDevice]: the window's swapchain
// format, or FormatUndefined for a device with no window.
func (d *Device) SurfaceFormat() gfx.TextureFormat { return d.surfFmt }

// AcquireSurface implements [gfx.SurfaceDevice]. It asks the window for the
// image of the frame being drawn and lends it to the renderer under one
// texture handle, which stays the same while the device lives. A device
// with no window returns an error wrapping [gfx.ErrUnsupported].
func (d *Device) AcquireSurface() (gfx.SurfaceTexture, bool, error) {
	if d.surface == nil {
		return gfx.SurfaceTexture{}, false, fmt.Errorf("%w: device has no window surface", gfx.ErrUnsupported)
	}
	v, w, h, ok := d.surface.Frame()
	if !ok {
		return gfx.SurfaceTexture{}, false, nil
	}
	view, isView := v.(*gw.TextureView)
	if !isView || view == nil || w == 0 || h == 0 {
		return gfx.SurfaceTexture{}, false, fmt.Errorf("wgpu: window surface image is %T, %dx%d", v, w, h)
	}
	d.mu.Lock()
	defer d.mu.Unlock()
	if d.closed {
		return gfx.SurfaceTexture{}, false, gfx.ErrClosed
	}
	obj := textureObj{view: view, w: w, h: h, format: d.surfFmt, label: "surface", borrowed: true}
	if o, ok := d.textures.Get(core.Handle[textureObj](d.surfTex)); ok {
		*o = obj
	} else {
		d.surfTex = uint64(d.textures.Insert(obj))
	}
	return gfx.SurfaceTexture{Texture: gfx.TextureID(d.surfTex), Width: w, Height: h, Format: d.surfFmt}, true, nil
}

// dropSurfaceLocked forgets the borrowed swapchain image.
func (d *Device) dropSurfaceLocked() {
	d.textures.Remove(core.Handle[textureObj](d.surfTex))
	d.surfTex = 0
}

// Rebuild replaces the device with a new one requested from the same
// adapter with the same limits and features: the recovery path for a lost
// device (§6, decision 0020). Every object must have been released first
// (close the renderer); objects still alive are freed and reported as an
// error wrapping [gfx.ErrLeakedHandles], and their handles are stale either
// way. A device adopted from the window library cannot be rebuilt here: the
// library owns it and ends its run when it is lost, so Rebuild returns an
// error wrapping [gfx.ErrUnsupported].
func (d *Device) Rebuild() error {
	return d.rebuild(d.ad.RequestDevice)
}

func (d *Device) rebuild(request func(*gw.DeviceDescriptor) (*gw.Device, error)) error {
	if d.adopted {
		return fmt.Errorf("%w: the window library owns this device", gfx.ErrUnsupported)
	}
	d.mu.Lock()
	if d.closed {
		d.mu.Unlock()
		return gfx.ErrClosed
	}
	d.mu.Unlock()
	waitErr := d.dev.WaitIdle()
	for _, c := range d.cbs {
		d.dev.FreeCommandBuffer(c.cb)
	}
	d.cbs = d.cbs[:0]
	d.mu.Lock()
	live := d.releaseAllLocked()
	d.mu.Unlock()
	// Close still owns the old device until a replacement is available.
	// A failed request must leave the adapter alive for the next attempt.
	dev, err := request(&d.devDesc)
	if err != nil {
		return fmt.Errorf("wgpu: rebuild: request device: %w", err)
	}
	d.dev.Release()
	d.dev, d.queue = dev, dev.Queue()
	d.state.reset()
	var errs []error
	if waitErr != nil {
		errs = append(errs, fmt.Errorf("wgpu: rebuild: wait idle: %w", waitErr))
	}
	if live.Total() != 0 {
		errs = append(errs, fmt.Errorf("%w: %s", gfx.ErrLeakedHandles, live))
	}
	return errors.Join(errs...)
}

// backendName maps the library's backend to the engine's name.
func backendName(b gputypes.Backend) gfx.Backend {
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

func (d *Device) invalid(r gfx.Resource) error {
	return fmt.Errorf("%w: %s", gfx.ErrInvalidHandle, r)
}

// CreateBuffer implements [gfx.Device].
func (d *Device) CreateBuffer(desc *gfx.BufferDesc) (gfx.BufferID, error) {
	return d.createBuffer(desc, 0)
}

func (d *Device) createBuffer(desc *gfx.BufferDesc, extra gputypes.BufferUsage) (gfx.BufferID, error) {
	if desc.Size > d.caps.Limits.MaxBufferSize {
		return 0, over(desc.Label, "MaxBufferSize", desc.Size, d.caps.Limits.MaxBufferSize)
	}
	if desc.Async && !d.caps.Features.Has(gfx.FeatureAsyncCompute) {
		return 0, fmt.Errorf("%w: buffer %q for a second queue", gfx.ErrUnsupported, desc.Label)
	}
	b, err := d.dev.CreateBuffer(&gw.BufferDescriptor{Label: desc.Label, Size: desc.Size, Usage: bufferUsage(desc.Usage) | extra, AsyncCompute: desc.Async})
	if err != nil {
		return 0, fmt.Errorf("wgpu: buffer %q: %w", desc.Label, err)
	}
	d.mu.Lock()
	defer d.mu.Unlock()
	if d.closed {
		b.Release()
		return 0, gfx.ErrClosed
	}
	d.stats.Memory[desc.Tag] += desc.Size
	return gfx.BufferID(d.buffers.Insert(bufferObj{b: b, size: desc.Size, label: desc.Label, tag: desc.Tag})), nil
}

// WriteBuffer implements [gfx.Device].
func (d *Device) WriteBuffer(id gfx.BufferID, offset uint64, data []byte) error {
	return d.writeBuffer(d.queue, id, offset, data)
}

func (d *Device) writeBuffer(q *gw.Queue, id gfx.BufferID, offset uint64, data []byte) error {
	d.mu.Lock()
	o, ok := d.buffers.Get(core.Handle[bufferObj](id))
	var b *gw.Buffer
	if ok {
		b = o.b
	}
	d.mu.Unlock()
	if !ok {
		return d.invalid(id.Resource())
	}
	return d.recordUpload(len(data), q.WriteBuffer(b, offset, data))
}

// CreateTexture implements [gfx.Device].
func (d *Device) CreateTexture(desc *gfx.TextureDesc) (gfx.TextureID, error) {
	if err := d.checkTexture(desc); err != nil {
		return 0, err
	}
	format, err := textureFormat(desc.Format)
	if err != nil {
		return 0, err
	}
	if !d.caps.Features.Samples(desc.Format) {
		return 0, fmt.Errorf("%w: texture %q: %s needs %s", gfx.ErrUnsupported, desc.Label, desc.Format, compressionFeature(desc.Format))
	}
	layers, mips := desc.LayerCount(), desc.MipCount()
	if desc.Usage&gfx.TextureShadingRate != 0 {
		if err := gfx.CheckShadingRateTexture(d.caps.Features, desc); err != nil {
			return 0, err
		}
	}
	t, err := d.dev.CreateTexture(&gw.TextureDescriptor{
		Label:         desc.Label,
		Size:          gw.Extent3D{Width: desc.Width, Height: desc.Height, DepthOrArrayLayers: layers},
		MipLevelCount: mips,
		SampleCount:   max(desc.SampleCount, 1),
		Dimension:     gputypes.TextureDimension2D,
		Format:        format,
		Usage:         textureUsage(desc.Usage),
	})
	if err != nil {
		return 0, fmt.Errorf("wgpu: texture %q: %w", desc.Label, err)
	}
	obj := textureObj{t: t, samples: max(desc.SampleCount, 1), w: desc.Width, h: desc.Height, layers: layers, mips: mips,
		format: desc.Format, label: desc.Label, bytes: desc.Bytes(), tag: desc.Tag}
	simple := layers == 1 && mips == 1 && desc.Dimension == gfx.TextureDim2D
	if desc.Usage&gfx.TextureRenderTarget != 0 && layers == 1 && mips == 1 {
		if obj.view, err = d.dev.CreateTextureView(t, nil); err != nil {
			releaseTexture(obj)
			return 0, fmt.Errorf("wgpu: texture %q: view: %w", desc.Label, err)
		}
	}
	if desc.Usage&gfx.TextureSampled != 0 {
		if simple && !desc.Format.IsDepth() && obj.view != nil {
			obj.sampled = obj.view
		} else {
			aspect := gputypes.TextureAspectAll
			if desc.Format.IsDepth() {
				aspect = gputypes.TextureAspectDepthOnly
			}
			if obj.sampled, err = d.dev.CreateTextureView(t, &gw.TextureViewDescriptor{
				Label: desc.Label + ".sampled", Format: format, Dimension: viewDimension(desc.Dimension),
				Aspect: aspect, MipLevelCount: mips, ArrayLayerCount: layers,
			}); err != nil {
				releaseTexture(obj)
				return 0, fmt.Errorf("wgpu: texture %q: sampled view: %w", desc.Label, err)
			}
		}
	}
	if desc.Usage&gfx.TextureRenderTarget != 0 && obj.view == nil {
		obj.atts = make([]*gw.TextureView, layers*mips)
	}
	d.mu.Lock()
	defer d.mu.Unlock()
	if d.closed {
		releaseTexture(obj)
		return 0, gfx.ErrClosed
	}
	d.stats.Memory[desc.Tag] += obj.bytes
	return gfx.TextureID(d.textures.Insert(obj)), nil
}

// attachment returns the view of one layer and mip of t to render into,
// making it on first use. Called with d.mu held.
func (d *Device) attachment(t *textureObj, layer, mip uint32) (*gw.TextureView, error) {
	if layer == 0 && mip == 0 && t.view != nil {
		return t.view, nil
	}
	if t.atts == nil || layer >= t.layers || mip >= t.mips {
		return nil, fmt.Errorf("wgpu: texture %q has no attachment layer %d mip %d", t.label, layer, mip)
	}
	i := layer*t.mips + mip
	if v := t.atts[i]; v != nil {
		return v, nil
	}
	f, err := textureFormat(t.format)
	if err != nil {
		return nil, err
	}
	v, err := d.dev.CreateTextureView(t.t, &gw.TextureViewDescriptor{Label: t.label, Format: f,
		Dimension: gputypes.TextureViewDimension2D, Aspect: gputypes.TextureAspectAll,
		BaseMipLevel: mip, MipLevelCount: 1, BaseArrayLayer: layer, ArrayLayerCount: 1})
	if err != nil {
		return nil, fmt.Errorf("wgpu: texture %q layer %d mip %d: %w", t.label, layer, mip, err)
	}
	t.atts[i] = v
	return v, nil
}

// WriteTexture implements [gfx.Device].
func (d *Device) WriteTexture(id gfx.TextureID, mip, layer uint32, data []byte) error {
	d.mu.Lock()
	o, ok := d.textures.Get(core.Handle[textureObj](id))
	var t textureObj
	if ok {
		t = *o
	}
	d.mu.Unlock()
	if !ok || t.borrowed {
		return d.invalid(id.Resource())
	}
	if mip >= t.mips || layer >= t.layers {
		return fmt.Errorf("wgpu: WriteTexture(%q): no mip %d layer %d", t.label, mip, layer)
	}
	if want := gfx.LevelBytes(t.format, t.w, t.h, mip); uint64(len(data)) != want {
		return fmt.Errorf("wgpu: WriteTexture(%q) mip %d: %d bytes, want %d", t.label, mip, len(data), want)
	}
	mw, mh := gfx.MipSize(t.w, t.h, mip)
	b := t.format.BlockSize()
	bw, bh := (mw+b-1)/b, (mh+b-1)/b
	dst := &gw.ImageCopyTexture{Texture: t.t, MipLevel: mip, Origin: gw.Origin3D{Z: layer}}
	extent := &gw.Extent3D{Width: bw * b, Height: bh * b, DepthOrArrayLayers: 1}
	rowBytes := bw * uint32(t.format.BlockBytes())
	if t.format.IsCompressed() && d.caps.Backend != gfx.BackendSoftware && d.caps.Backend != gfx.BackendGLES {
		return d.recordUpload(len(data), d.copyBlocks(dst, extent, data, rowBytes, bh))
	}
	return d.recordUpload(len(data), d.queue.WriteTexture(dst, data, &gw.ImageDataLayout{BytesPerRow: rowBytes, RowsPerImage: bh}, extent))
}

// copyBlocks uploads block-compressed data through a staging buffer of its
// own. The library's Queue.WriteTexture stages uploads in a shared belt at
// 4-byte alignment, so after an odd-sized buffer write a BC upload starts
// at an offset that is not a whole block, which Vulkan (and DX12) reject
// (VUID-vkCmdCopyBufferToImage-dstImage-07975). Here the copy starts at
// offset 0 with rows padded to 256 bytes, as WebGPU requires.
func (d *Device) copyBlocks(dst *gw.ImageCopyTexture, extent *gw.Extent3D, data []byte, rowBytes, rows uint32) error {
	pitch := (rowBytes + 255) &^ 255
	padded := make([]byte, int(pitch*rows))
	for y := range rows {
		copy(padded[y*pitch:], data[y*rowBytes:(y+1)*rowBytes])
	}
	staging, err := d.dev.CreateBuffer(&gw.BufferDescriptor{Label: "texture-upload", Size: uint64(len(padded)),
		Usage: gw.BufferUsageCopySrc | gw.BufferUsageCopyDst})
	if err != nil {
		return fmt.Errorf("wgpu: upload buffer: %w", err)
	}
	defer staging.Release() // the library keeps it until the copy has run
	if err := d.queue.WriteBuffer(staging, 0, padded); err != nil {
		return fmt.Errorf("wgpu: upload: %w", err)
	}
	enc, err := d.dev.CreateCommandEncoder(nil)
	if err != nil {
		return fmt.Errorf("wgpu: command encoder: %w", err)
	}
	enc.CopyBufferToTexture(staging, dst.Texture, []gw.BufferTextureCopy{{
		BufferLayout: gw.ImageDataLayout{BytesPerRow: pitch, RowsPerImage: rows},
		TextureBase:  *dst,
		Size:         *extent,
	}})
	cb, err := enc.Finish()
	if err != nil {
		return fmt.Errorf("wgpu: finish: %w", err)
	}
	idx, err := d.submitBuffer(cb, false)
	if err != nil {
		d.dev.FreeCommandBuffer(cb)
		return fmt.Errorf("wgpu: submit: %w", err)
	}
	d.cbs = append(d.cbs, inflightCB{cb, gfx.SubmissionIndex(idx)})
	d.mu.Lock()
	d.stats.Submits++
	d.mu.Unlock()
	return nil
}

// CreateSampler implements [gfx.Device].
func (d *Device) CreateSampler(desc *gfx.SamplerDesc) (gfx.SamplerID, error) {
	a := addressMode(desc.Address)
	sd := &gw.SamplerDescriptor{Label: desc.Label, AddressModeU: a, AddressModeV: a, AddressModeW: a,
		MagFilter: filterMode(desc.Filter), MinFilter: filterMode(desc.Filter), MipmapFilter: filterMode(desc.MipFilter)}
	if desc.Anisotropy > 1 {
		if desc.Anisotropy > 16 || desc.Filter != gfx.FilterLinear || desc.MipFilter != gfx.FilterLinear {
			return 0, fmt.Errorf("wgpu: sampler %q requires linear filters and anisotropy <= 16", desc.Label)
		}
		if d.ad.DownlevelCapabilities().Flags.Contains(gputypes.DownlevelFlagsAnisotropicFiltering) {
			sd.Anisotropy = desc.Anisotropy
		}
	}
	if desc.Compare != gfx.CompareUndefined {
		sd.Compare = compareFunction(desc.Compare)
	}
	smp, err := d.dev.CreateSampler(sd)
	if err != nil {
		return 0, fmt.Errorf("wgpu: sampler %q: %w", desc.Label, err)
	}
	d.mu.Lock()
	defer d.mu.Unlock()
	if d.closed {
		smp.Release()
		return 0, gfx.ErrClosed
	}
	return gfx.SamplerID(d.samplers.Insert(samplerObj{smp})), nil
}

// CreateShader implements [gfx.Device].
func (d *Device) CreateShader(desc *gfx.ShaderDesc) (gfx.ShaderID, error) {
	return d.createModule(&gw.ShaderModuleDescriptor{Label: desc.Label, WGSL: desc.WGSL})
}

func (d *Device) createModule(desc *gw.ShaderModuleDescriptor) (gfx.ShaderID, error) {
	m, err := d.dev.CreateShaderModule(desc)
	if err != nil {
		return 0, fmt.Errorf("wgpu: shader %q: %w", desc.Label, err)
	}
	d.mu.Lock()
	defer d.mu.Unlock()
	if d.closed {
		m.Release()
		return 0, gfx.ErrClosed
	}
	return gfx.ShaderID(d.shaders.Insert(shaderObj{m})), nil
}

// CreateBindGroupLayout implements [gfx.Device]. Fragment-only storage
// bindings are widened to vertex and fragment (Metal, S0).
func (d *Device) CreateBindGroupLayout(desc *gfx.BindGroupLayoutDesc) (gfx.BindGroupLayoutID, error) {
	limit := d.caps.Limits.MaxBindingsPerBindGroup
	if n := uint64(len(desc.Entries)); n > limit {
		return 0, over(desc.Label, "MaxBindingsPerBindGroup", n, limit)
	}
	entries := make([]gputypes.BindGroupLayoutEntry, len(desc.Entries))
	var arrays []gw.BindingArray
	for i, e := range desc.Entries {
		if e.Count > 0 {
			if !d.caps.Features.Has(gfx.FeatureBindlessTextures) {
				return 0, fmt.Errorf("wgpu: layout %q: binding %d is an array: %w", desc.Label, e.Binding, gfx.ErrUnsupported)
			}
			arrays = append(arrays, gw.BindingArray{Binding: e.Binding, Count: e.Count})
		}
		if n := uint64(e.Binding) + 1; n > limit {
			return 0, over(desc.Label, "MaxBindingsPerBindGroup", n, limit)
		}
		le, err := layoutEntry(e)
		if err != nil {
			return 0, fmt.Errorf("wgpu: layout %q: %w", desc.Label, err)
		}
		entries[i] = le
	}
	l, err := d.dev.CreateBindGroupLayout(&gw.BindGroupLayoutDescriptor{Label: desc.Label, Entries: entries, Arrays: arrays})
	if err != nil {
		return 0, fmt.Errorf("wgpu: layout %q: %w", desc.Label, err)
	}
	d.mu.Lock()
	defer d.mu.Unlock()
	if d.closed {
		l.Release()
		return 0, gfx.ErrClosed
	}
	return gfx.BindGroupLayoutID(d.layouts.Insert(layoutObj{l, slices.Clone(desc.Entries)})), nil
}

// CreatePipeline implements [gfx.Device].
func (d *Device) CreatePipeline(desc *gfx.PipelineDesc) (gfx.PipelineID, error) {
	if err := d.checkGraphics(desc); err != nil {
		return 0, err
	}
	mod, bgls, err := d.pipelineInputs(desc.Label, desc.Shader, desc.BindGroupLayouts, desc.VertexBuffers)
	if err != nil {
		return 0, err
	}
	rd, err := pipelineDescriptor(desc, mod)
	if err != nil {
		return 0, fmt.Errorf("wgpu: pipeline %q: %w", desc.Label, err)
	}
	layout, err := d.dev.CreatePipelineLayout(&gw.PipelineLayoutDescriptor{Label: desc.Label, BindGroupLayouts: bgls})
	if err != nil {
		return 0, fmt.Errorf("wgpu: pipeline %q: layout: %w", desc.Label, err)
	}
	rd.Layout = layout
	p, err := d.dev.CreateRenderPipeline(rd)
	if err != nil {
		layout.Release()
		return 0, fmt.Errorf("wgpu: pipeline %q: %w", desc.Label, err)
	}
	d.mu.Lock()
	defer d.mu.Unlock()
	if d.closed {
		p.Release()
		layout.Release()
		return 0, gfx.ErrClosed
	}
	return gfx.PipelineID(d.pipelines.Insert(pipelineObj{p: p, layout: layout})), nil
}

// CreateComputePipeline implements [gfx.Device].
func (d *Device) CreateComputePipeline(desc *gfx.ComputePipelineDesc) (gfx.PipelineID, error) {
	mod, bgls, err := d.pipelineInputs(desc.Label, desc.Shader, desc.BindGroupLayouts, nil)
	if err != nil {
		return 0, err
	}
	layout, err := d.dev.CreatePipelineLayout(&gw.PipelineLayoutDescriptor{Label: desc.Label, BindGroupLayouts: bgls})
	if err != nil {
		return 0, fmt.Errorf("wgpu: compute pipeline %q: layout: %w", desc.Label, err)
	}
	p, err := d.dev.CreateComputePipeline(&gw.ComputePipelineDescriptor{Label: desc.Label, Layout: layout,
		Module: mod, EntryPoint: desc.Entry})
	if err != nil {
		layout.Release()
		return 0, fmt.Errorf("wgpu: compute pipeline %q: %w", desc.Label, err)
	}
	d.mu.Lock()
	defer d.mu.Unlock()
	if d.closed {
		p.Release()
		layout.Release()
		return 0, gfx.ErrClosed
	}
	return gfx.PipelineID(d.pipelines.Insert(pipelineObj{cp: p, layout: layout})), nil
}

// release frees the pipeline's objects.
func (o *pipelineObj) release() {
	if o.p != nil {
		o.p.Release()
	}
	if o.cp != nil {
		o.cp.Release()
	}
	o.layout.Release()
}

// CreateBindGroup implements [gfx.Device].
func (d *Device) CreateBindGroup(desc *gfx.BindGroupDesc) (gfx.BindGroupID, error) {
	d.mu.Lock()
	l, ok := d.layouts.Get(core.Handle[layoutObj](desc.Layout))
	var layout *gw.BindGroupLayout
	if ok {
		layout = l.l
	}
	entries := make([]gw.BindGroupEntry, len(desc.Entries))
	for i, e := range desc.Entries {
		entries[i] = gw.BindGroupEntry{Binding: e.Binding, Offset: e.Offset, Size: e.Size}
		switch {
		case e.Texture != 0:
			t, tok := d.textures.Get(core.Handle[textureObj](e.Texture))
			if !tok || t.sampled == nil {
				ok = false
			} else {
				entries[i].TextureView = t.sampled
			}
		case e.Sampler != 0:
			smp, sok := d.samplers.Get(core.Handle[samplerObj](e.Sampler))
			if !sok {
				ok = false
			} else {
				entries[i].Sampler = smp.s
			}
		default:
			b, bok := d.buffers.Get(core.Handle[bufferObj](e.Buffer))
			if !bok {
				ok = false
			} else {
				if ok {
					if err := d.checkRange(desc.Label, l, e, b.size); err != nil {
						d.mu.Unlock()
						return 0, err
					}
				}
				entries[i].Buffer = b.b
			}
		}
		if !ok {
			break
		}
	}
	arrays := make([]gw.TextureArray, len(desc.Arrays))
	for i, a := range desc.Arrays {
		arrays[i] = gw.TextureArray{Binding: a.Binding, Views: make([]*gw.TextureView, len(a.Textures))}
		for j, id := range a.Textures {
			t, tok := d.textures.Get(core.Handle[textureObj](id))
			if !tok || t.sampled == nil {
				ok = false
				break
			}
			arrays[i].Views[j] = t.sampled
		}
	}
	d.mu.Unlock()
	if !ok {
		return 0, fmt.Errorf("wgpu: bind group %q: %w: layout, buffer, sampled texture or sampler", desc.Label, gfx.ErrInvalidHandle)
	}
	g, err := d.dev.CreateBindGroup(&gw.BindGroupDescriptor{Label: desc.Label, Layout: layout, Entries: entries, TextureArrays: arrays})
	if err != nil {
		return 0, fmt.Errorf("wgpu: bind group %q: %w", desc.Label, err)
	}
	d.mu.Lock()
	defer d.mu.Unlock()
	if d.closed {
		g.Release()
		return 0, gfx.ErrClosed
	}
	return gfx.BindGroupID(d.bindGroups.Insert(bindGroupObj{g: g})), nil
}

// Bytes implements [gfx.Device].
func (d *Device) Bytes(r gfx.Resource) uint64 {
	d.mu.Lock()
	defer d.mu.Unlock()
	switch r.Kind {
	case gfx.KindBuffer:
		if o, ok := d.buffers.Get(core.Handle[bufferObj](r.ID)); ok {
			return o.size
		}
	case gfx.KindTexture:
		if o, ok := d.textures.Get(core.Handle[textureObj](r.ID)); ok && !o.borrowed {
			return o.bytes
		}
	}
	return 0
}

// Release implements [gfx.Device].
func (d *Device) Release(r gfx.Resource) error {
	d.mu.Lock()
	defer d.mu.Unlock()
	if d.closed {
		return gfx.ErrClosed
	}
	if !d.releaseLocked(r) {
		return d.invalid(r)
	}
	return nil
}

func (d *Device) releaseLocked(r gfx.Resource) bool {
	switch r.Kind {
	case gfx.KindBuffer:
		h := core.Handle[bufferObj](r.ID)
		if o, ok := d.buffers.Get(h); ok {
			o.b.Release()
			d.stats.Memory[o.tag] -= o.size
			return d.buffers.Remove(h)
		}
	case gfx.KindTexture:
		h := core.Handle[textureObj](r.ID)
		if o, ok := d.textures.Get(h); ok {
			if !o.borrowed {
				releaseTexture(*o)
				d.stats.Memory[o.tag] -= o.bytes
			}
			return d.textures.Remove(h)
		}
	case gfx.KindShader:
		h := core.Handle[shaderObj](r.ID)
		if o, ok := d.shaders.Get(h); ok {
			o.m.Release()
			return d.shaders.Remove(h)
		}
	case gfx.KindBindGroupLayout:
		h := core.Handle[layoutObj](r.ID)
		if o, ok := d.layouts.Get(h); ok {
			o.l.Release()
			return d.layouts.Remove(h)
		}
	case gfx.KindPipeline:
		h := core.Handle[pipelineObj](r.ID)
		if o, ok := d.pipelines.Get(h); ok {
			o.release()
			return d.pipelines.Remove(h)
		}
	case gfx.KindBindGroup:
		h := core.Handle[bindGroupObj](r.ID)
		if o, ok := d.bindGroups.Get(h); ok {
			o.g.Release()
			o.rays.release()
			return d.bindGroups.Remove(h)
		}
	case gfx.KindSampler:
		h := core.Handle[samplerObj](r.ID)
		if o, ok := d.samplers.Get(h); ok {
			o.s.Release()
			return d.samplers.Remove(h)
		}
	}
	return false
}

func releaseTexture(o textureObj) {
	for _, v := range o.atts {
		if v != nil {
			v.Release()
		}
	}
	if o.sampled != nil && o.sampled != o.view {
		o.sampled.Release()
	}
	if o.view != nil {
		o.view.Release()
	}
	if o.t != nil {
		o.t.Release()
	}
}

func (d *Device) liveLocked() gfx.HandleCounts {
	var c gfx.HandleCounts
	c[gfx.KindBuffer] = d.buffers.Len()
	c[gfx.KindTexture] = d.textures.Len()
	if d.textures.Contains(core.Handle[textureObj](d.surfTex)) {
		c[gfx.KindTexture]-- // the borrowed swapchain image
	}
	c[gfx.KindShader] = d.shaders.Len()
	c[gfx.KindBindGroupLayout] = d.layouts.Len()
	c[gfx.KindPipeline] = d.pipelines.Len()
	c[gfx.KindBindGroup] = d.bindGroups.Len()
	c[gfx.KindSampler] = d.samplers.Len()
	return c
}

// Stats implements [gfx.Device].
func (d *Device) Stats() gfx.DeviceStats {
	d.mu.Lock()
	defer d.mu.Unlock()
	s := d.stats
	s.Live = d.liveLocked()
	if m, ok := any(d.ad).(memoryBudgeter); ok && d.ad != nil {
		s.HeapBudget, s.HeapUsage = d.heap.read(m, time.Now(), s.Memory.Total())
	}
	return s
}

// Completed implements [gfx.Device].
func (d *Device) Completed() gfx.SubmissionIndex { return gfx.SubmissionIndex(d.queue.Poll()) }

// Wait implements [gfx.Device]. Wait only for the oldest required
// submission on timeline devices so newer frames stay in flight.
func (d *Device) Wait(i gfx.SubmissionIndex) error {
	if d.Completed() < i {
		start := time.Now()
		err := d.dev.WaitSubmission(uint64(i))
		d.waited.Add(int64(time.Since(start)))
		if err != nil {
			return fmt.Errorf("wgpu: wait for submission %d: %w", i, err)
		}
	}
	d.freeCommandBuffers()
	return nil
}

// freeCommandBuffers returns the command buffers of completed submissions
// to the library's pool.
func (d *Device) freeCommandBuffers() {
	done := d.Completed()
	n := 0
	for n < len(d.cbs) && d.cbs[n].idx <= done {
		d.dev.FreeCommandBuffer(d.cbs[n].cb)
		d.cbs[n] = inflightCB{}
		n++
	}
	d.cbs = d.cbs[:copy(d.cbs, d.cbs[n:])]
}

// Close implements [gfx.Device]. It waits for the GPU, frees anything
// still alive (reporting it as leaked), then the device, adapter and
// instance, in that order: releasing the device with live children is a
// Vulkan validation error (S0, bug 1).
func (d *Device) Close() error {
	d.mu.Lock()
	if d.closed {
		d.mu.Unlock()
		return nil
	}
	d.closed = true
	d.mu.Unlock()

	waitErr := d.dev.WaitIdle()
	for _, c := range d.cbs {
		d.dev.FreeCommandBuffer(c.cb)
	}
	d.cbs = nil

	d.mu.Lock()
	live := d.releaseAllLocked()
	d.mu.Unlock()

	if !d.adopted {
		d.dev.Release()
		d.ad.Release()
		d.inst.Release()
	}

	var errs []error
	if waitErr != nil {
		errs = append(errs, fmt.Errorf("wgpu: close: wait idle: %w", waitErr))
	}
	if live.Total() != 0 {
		errs = append(errs, fmt.Errorf("%w: %s", gfx.ErrLeakedHandles, live))
	}
	return errors.Join(errs...)
}

// releaseAllLocked frees every live object, children first, and returns
// how many there were. The borrowed swapchain image is not counted.
func (d *Device) releaseAllLocked() gfx.HandleCounts {
	d.dropSurfaceLocked()
	live := d.liveLocked()
	for _, kind := range []gfx.ResourceKind{gfx.KindBindGroup, gfx.KindPipeline, gfx.KindBindGroupLayout,
		gfx.KindShader, gfx.KindSampler, gfx.KindTexture, gfx.KindBuffer} {
		for _, id := range d.handles(kind) {
			d.releaseLocked(gfx.Resource{Kind: kind, ID: id})
		}
	}
	return live
}

func (d *Device) handles(kind gfx.ResourceKind) []uint64 {
	var ids []uint64
	add := func(h uint64) { ids = append(ids, h) }
	switch kind {
	case gfx.KindBuffer:
		for h := range d.buffers.All() {
			add(uint64(h))
		}
	case gfx.KindTexture:
		for h := range d.textures.All() {
			add(uint64(h))
		}
	case gfx.KindShader:
		for h := range d.shaders.All() {
			add(uint64(h))
		}
	case gfx.KindBindGroupLayout:
		for h := range d.layouts.All() {
			add(uint64(h))
		}
	case gfx.KindPipeline:
		for h := range d.pipelines.All() {
			add(uint64(h))
		}
	case gfx.KindBindGroup:
		for h := range d.bindGroups.All() {
			add(uint64(h))
		}
	case gfx.KindSampler:
		for h := range d.samplers.All() {
			add(uint64(h))
		}
	}
	return ids
}

// Plugin provides [gfx.CapDevice] with a gogpu/wgpu device. Init stores
// the device as the App's [gfx.Device] resource; Shutdown closes it after
// the renderer (reverse order), and reports leaked handles.
//
// When a window plugin has stored a [gfx.Surface] (it provides
// [gfx.CapSurface], which this plugin lists in OptionalAfter), Init adopts
// the window library's device with [Adopt] and the device can draw into
// the window. Otherwise Init opens a device with no window ([Open]).
type Plugin struct {
	core.BasePlugin
	Config Config
	dev    *Device
}

// NewPlugin returns a device plugin for cfg.
func NewPlugin(cfg Config) *Plugin { return &Plugin{Config: cfg} }

// ID implements [core.Plugin].
func (*Plugin) ID() string { return "render.wgpu" }

// Provides implements [core.Plugin].
func (*Plugin) Provides() []core.Capability { return []core.Capability{gfx.CapDevice} }

// OptionalAfter implements [core.Plugin]: the window, when there is one,
// starts first.
func (*Plugin) OptionalAfter() []core.Capability { return []core.Capability{gfx.CapSurface} }

// Init adopts the window's device, or opens one.
func (p *Plugin) Init(app *core.App) error {
	open := func() (*Device, error) { return Open(p.Config) }
	if s, ok := app.Resource[gfx.Surface](); ok && s != nil {
		open = func() (*Device, error) { return Adopt(s) }
	}
	dev, err := open()
	if err != nil {
		return err
	}
	p.dev = dev
	app.SetResource[gfx.Device](dev)
	p.report(dev)
	return nil
}

// report logs the adapter the device runs on, with its driver version
// (§15.12), and warns when it is a software or fallback one.
func (p *Plugin) report(d *Device) {
	log := p.Config.Logger
	if log == nil {
		log = slog.Default()
	}
	c := d.Caps()
	args := []any{"backend", c.Backend, "type", c.DeviceType, "adapter", c.Adapter, "driver", c.Driver, "window", d.adopted}
	switch {
	case d.fellBack != nil:
		log.Warn("render: no usable GPU adapter on the primary backend; drawing with the software driver", append(args, "reason", d.fellBack)...)
	case c.DeviceType == gfx.DeviceCPU:
		log.Warn("render: the adapter is a software driver; drawing will be slow", args...)
	default:
		log.Info("render: adapter", args...)
	}
}

// Shutdown closes the device.
func (p *Plugin) Shutdown(app *core.App) error {
	app.RemoveResource[gfx.Device]()
	return p.dev.Close()
}

// Device returns the device after Init.
func (p *Plugin) Device() *Device { return p.dev }

// compressionFeature names the WebGPU feature a compressed format needs.
func compressionFeature(f gfx.TextureFormat) string {
	switch {
	case f.IsETC2():
		return "texture-compression-etc2"
	case f.IsASTC():
		return "texture-compression-astc"
	}
	return "texture-compression-bc"
}

func (d *Device) recordUpload(size int, err error) error {
	if err == nil {
		d.uploaded.Add(uint64(size))
	}
	return err
}

// ProfileCounters reports the submitted upload payload, live tracked bytes
// and time blocked on outstanding submissions. No driver query or readback.
func (d *Device) ProfileCounters() (uint64, uint64, time.Duration) {
	d.mu.Lock()
	defer d.mu.Unlock()
	return d.uploaded.Load(), d.stats.Memory.Total(), time.Duration(d.waited.Load())
}

// SetHDR10Peak supplies optional mastering metadata to the acquired swapchain.
func (d *Device) SetHDR10Peak(nits float32) {
	if native, ok := any(d.dev).(interface{ SetHDR10Peak(float32) }); ok {
		native.SetHDR10Peak(nits)
	}
}

// VulkanScalerDevice returns the borrowed instance and the XeSS bridge,
// if any, whose extensions were enabled at device creation.
func (d *Device) VulkanScalerDevice() (uintptr, string) {
	var path string
	if v, ok := any(d.dev).(interface{ XeSSProvider() string }); ok {
		path = v.XeSSProvider()
	}
	return d.dev.HAL().Vulkan.Instance, path
}
