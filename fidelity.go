//go:build !nullbackend

package render

import (
	"errors"
	"fmt"
	"math"

	"github.com/trogonengine/core/contracts/gfx"
	"github.com/trogonengine/gpu/fsr3"
	"github.com/trogonengine/gpu/temporalsr"
)

type fidelityProvider struct {
	r   *Renderer
	lib interface {
		Call(*fsr3.Frame) error
		Close() error
	}
	backend     gfx.Backend
	linear      bool
	interpolate bool
	views       map[int]*fidelityView
}

type fidelityView struct {
	f             fsr3.Frame
	images        []gfx.TextureID
	depth, motion gfx.TextureID
	output        [2]gfx.BindGroupID
	pending       [3]gfx.SubmissionIndex
	failed        bool
}

// PrepareXeSS registers Vulkan extension and feature requirements before
// creating the window or device. Call release after creation, even on error.
func PrepareXeSS(path string) (release func(), err error) { return temporalsr.PrepareXeSS(path) }

// SetDLSS installs the NVIDIA Vulkan Super Resolution bridge.
func (r *Renderer) SetDLSS(path string) error {
	return r.setNativeScaler(path, "dlss", "NVIDIA DLSS", gfx.BackendVulkan, 0x10de)
}

// SetXeSS installs Intel XeSS-SR on a device created with PrepareXeSS.
// Intel also supports compatible GPUs from other vendors.
func (r *Renderer) SetXeSS(path string) error {
	return r.setNativeScaler(path, "xess", "Intel XeSS", gfx.BackendVulkan, 0)
}

// SetMetalFX installs Apple's MetalFX temporal scaler.
func (r *Renderer) SetMetalFX(path string) error {
	return r.setNativeScaler(path, "metalfx", "Apple MetalFX", gfx.BackendMetal, 0)
}

func (r *Renderer) setNativeScaler(path, symbol, name string, backend gfx.Backend, vendor uint32) error {
	if err := r.optionAllowed(name); err != nil {
		return err
	}
	caps := r.Caps()
	if r.aa != AATemporal || r.fsr() || caps.Backend != backend || (vendor != 0 && vendor != caps.VendorID) ||
		(caps.DeviceType != gfx.DeviceIntegratedGPU && caps.DeviceType != gfx.DeviceDiscreteGPU) {
		return fmt.Errorf("render: %s requires compatible %s hardware and temporal AA: %w", name, backend, gfx.ErrUnsupported)
	}
	var instance uintptr
	if backend == gfx.BackendVulkan {
		source, ok := r.dev.(interface{ VulkanScalerDevice() (uintptr, string) })
		if !ok {
			return gfx.ErrUnsupported
		}
		var prepared string
		instance, prepared = source.VulkanScalerDevice()
		if symbol == "xess" && (prepared == "" || path != prepared) {
			return fmt.Errorf("render: create the Vulkan device with PrepareXeSS first: %w", gfx.ErrUnsupported)
		}
	}
	lib, err := temporalsr.Open(path, symbol, instance)
	if errors.Is(err, errors.ErrUnsupported) {
		return gfx.ErrUnsupported
	}
	if err != nil {
		return err
	}
	p := &fidelityProvider{r: r, lib: lib, linear: true, backend: backend, views: make(map[int]*fidelityView)}
	return p.install(TemporalAdapter{Name: name, Backend: backend, VendorID: vendor})
}

// SetFSR3 enables AMD FidelityFX Super Resolution 3 with optional optical
// flow interpolation on Vulkan. Pass the absolute path of a trusted native
// library built with tools/fsr3/build.sh. Use SetTemporalAdapter(nil) to
// detach. Requires AATemporal, SDR and an infinite reverse-Z perspective.
func (r *Renderer) SetFSR3(path string, generate bool) error {
	if err := r.optionAllowed("FSR 3"); err != nil {
		return err
	}
	if r.aa != AATemporal || r.fsr() || r.Caps().Backend != gfx.BackendVulkan {
		return fmt.Errorf("render: FSR 3 requires Vulkan, AATemporal and no spatial upscaler: %w", gfx.ErrUnsupported)
	}
	required := gfx.FeatureNativeStorage
	if generate {
		required |= gfx.FeatureNativeStorageRead
	}
	if !r.Caps().Features.Has(required) {
		return fmt.Errorf("render: device lacks FSR 3 storage image support (interpolation %t): %w", generate, gfx.ErrUnsupported)
	}
	lib, err := fsr3.Open(path)
	if errors.Is(err, errors.ErrUnsupported) {
		return gfx.ErrUnsupported
	}
	if err != nil {
		return err
	}
	p := &fidelityProvider{r: r, lib: lib, backend: gfx.BackendVulkan, interpolate: generate, views: make(map[int]*fidelityView)}
	return p.install(TemporalAdapter{Name: "AMD FSR 3", Backend: gfx.BackendVulkan, Features: required})
}

func (p *fidelityProvider) motionFormat() gfx.TextureFormat {
	if p.linear {
		return gfx.FormatRG16Float
	}
	return hdrFormat
}

func (p *fidelityProvider) install(a TemporalAdapter) error {
	r, lib, generate := p.r, p.lib, p.interpolate
	keys := []gfx.PipelineKey{temporalKey(), r.scenePostKey(4|32, hdrFormat), fullscreenKey(fidelityShader, 1, gfx.FormatR32Float), fullscreenKey(fidelityShader, 2, p.motionFormat()), fullscreenKey(fidelityShader, 0, hdrFormat)}
	if generate {
		keys = append(keys, fullscreenKey(fidelityShader, 4, gfx.FormatRGBA8Unorm))
	}
	for _, key := range keys {
		if _, err := r.cache.Get(key); err != nil {
			_ = lib.Close()
			return err
		}
	}
	a.Upscale = p.upscale
	if generate {
		a.Generate = p.generate
	}
	if err := r.SetTemporalAdapter(&a); err != nil {
		_ = lib.Close()
		return err
	}
	for i := range r.views {
		r.views[i].taa.release(r)
		r.views[i].edges.release(r)
	}
	r.fidelity = p
	return nil
}

func (p *fidelityProvider) close() error {
	var err error
	for _, v := range p.views {
		err = errors.Join(err, v.release(p))
	}
	return errors.Join(err, p.lib.Close())
}

func (v *fidelityView) release(p *fidelityProvider) error {
	var err error
	if v.f.State != 0 {
		v.f.Command = 0
		err = p.lib.Call(&v.f)
	}
	for _, g := range v.output {
		p.r.Defer(g.Resource())
	}
	for _, id := range v.images {
		p.r.Defer(id.Resource())
	}
	return err
}

// The SDK caches native image handles and extents. A resize within a render target
// bucket also needs a fresh context and a cut.
func (p *fidelityProvider) prepare(ctx *gfx.PassContext, t *viewTargets) (*fidelityView, error) {
	r := p.r
	proj := ctx.View.Proj
	if proj[11] != -1 || proj[10] != 0 || proj[14] <= 0 || proj[5] <= 0 || (!p.linear && r.frame.Display[1] > 0) || t.w > t.nativeW || t.h > t.nativeH {
		return nil, fmt.Errorf("render: %s cannot use this projection, output or scale: %w", r.adapter.Name, gfx.ErrUnsupported)
	}
	if err := r.ensureVelocity(t); err != nil {
		return nil, err
	}
	v := p.views[ctx.ViewIndex]
	if v != nil && (v.failed || v.depth != t.depth || v.motion != t.taa.velocity || v.f.Width != t.w || v.f.Height != t.h || v.f.OutWidth != t.nativeW || v.f.OutHeight != t.nativeH) {
		if r.last != 0 {
			if err := r.dev.Wait(r.last); err != nil {
				return nil, err
			}
		}
		for i := range t.taa.frames {
			s := &t.taa.frames[i]
			r.Defer(s.input.Resource())
			s.input = 0
		}
		delete(p.views, ctx.ViewIndex)
		if err := v.release(p); err != nil {
			return nil, err
		}
		v = nil
	}
	if v == nil {
		v = &fidelityView{depth: t.depth, motion: t.taa.velocity}
		v.f = fsr3.Frame{Width: t.w, Height: t.h, OutWidth: t.nativeW, OutHeight: t.nativeH}
		if err := v.allocate(p); err != nil {
			_ = v.release(p)
			return nil, err
		}
		p.views[ctx.ViewIndex] = v
		t.taa.next.age = 0
	}
	f := &v.f
	// Record the previous draw's queue fence outside the native callback.
	// Intervening submissions can only delay retirement.
	if f.Index > 0 {
		v.pending[(f.Index-1)%3] = r.last
		done := r.dev.Completed()
		for f.Completed < f.Index {
			fence := v.pending[f.Completed%3]
			if fence > done {
				if f.Index-f.Completed < 3 {
					break
				}
				if err := r.dev.Wait(fence); err != nil {
					return nil, err
				}
				done = fence
			}
			f.Completed++
		}
	}
	inv := ctx.View.View.Inv()
	f.Eye = inv.Col(3).Vec3()
	f.Right = inv.Col(0).Vec3()
	f.Up = inv.Col(1).Vec3()
	f.Forward = inv.Col(2).Vec3().Mul(-1)
	f.NearZ = proj[14]
	f.FarZ = f.NearZ * 1e6
	f.FOV = float32(2 * math.Atan(1/float64(proj[5])))
	f.Elapsed = ctx.Packet.Elapsed * 1000
	if f.Elapsed <= 0 {
		f.Elapsed = 1000.0 / 60
	}
	return v, nil
}

func (v *fidelityView) allocate(p *fidelityProvider) error {
	r := p.r
	for i, suffix := range []string{".scene", ".depth", ".velocity", ".upscaled", ".midpoint"} {
		label := r.adapter.Name + suffix
		if i == 4 && !p.interpolate {
			break
		}
		w, h, format := v.f.Width, v.f.Height, hdrFormat
		if i == 1 {
			format = gfx.FormatR32Float
		}
		if i == 2 {
			format = p.motionFormat()
		}
		if i >= 3 {
			w, h = v.f.OutWidth, v.f.OutHeight
		}
		id, err := r.dev.CreateTexture(&gfx.TextureDesc{Label: label, Width: w, Height: h, Format: format, Usage: gfx.TextureCopySrc | gfx.TextureStorage | gfx.TextureRenderTarget | gfx.TextureSampled, Tag: gfx.MemRenderTarget})
		if err != nil {
			return err
		}
		v.images = append(v.images, id)
		if i >= 3 {
			velocity := v.motion
			if velocity == 0 {
				velocity = r.shared.white
			}
			b := temporalPassBindings{TaaScene: id, TaaDepth: v.depth, TaaMotion: velocity, TaaPrevious: r.shared.white}
			v.output[i-3], err = r.dev.CreateBindGroup(&gfx.BindGroupDesc{Label: label, Layout: r.lay.temporalPass, Entries: b.entries()})
			if err != nil {
				return err
			}
		}
	}
	if p.interpolate {
		v.f.Generate = 1
	}
	return nil
}

func (p *fidelityProvider) draw(c *gfx.CommandList, d TemporalDispatch, flag uint32, target gfx.TextureID, group gfx.BindGroupID) error {
	w, h, format := d.Width, d.Height, d.OutputFormat
	if flag == 1 || flag == 2 {
		w, h = d.InputWidth, d.InputHeight
	}
	if flag == 2 {
		format = p.motionFormat()
	}
	if flag == 1 {
		format = gfx.FormatR32Float
	}
	pipe, err := p.r.cache.Get(fullscreenKey(fidelityShader, flag, format))
	if err != nil {
		return err
	}
	c.BeginPass(gfx.RenderPassDesc{Label: "temporal.convert", Color: gfx.ColorAttachment{Target: target, Load: gfx.LoadClear}, Width: w, Height: h})
	c.SetPipeline(pipe)
	c.SetBindGroup(0, d.FrameGroup)
	c.SetBindGroup(groupTemporalPass, group)
	c.Draw(3, 1, 0, 0)
	c.EndPass()
	return nil
}

func (p *fidelityProvider) upscale(c *gfx.CommandList, d TemporalDispatch) error {
	v := p.views[d.View]
	for i := 1; i <= 2; i++ {
		if err := p.draw(c, d, uint32(i), v.images[i], d.InputGroup); err != nil {
			return err
		}
	}
	f := &v.f
	f.Reset = 0
	if d.Reset || f.Index == 0 {
		f.Reset = 1
	}
	f.JitterX = -d.Jitter[0] * float32(d.InputWidth) * .5
	f.JitterY = d.Jitter[1] * float32(d.InputHeight) * .5
	c.Native(gfx.NativeCompute{Backend: p.backend, Storage: v.images, Record: func(physical, device, command uintptr, images []uintptr) error {
		f.GPU, f.Device, f.Command = uint64(physical), uint64(device), uint64(command)
		for i, id := range images {
			f.Images[i] = uint64(id)
		}
		f.Index++
		err := p.lib.Call(f)
		f.Command = 0
		v.failed = err != nil
		return err
	}})
	return p.draw(c, d, 0, d.Output, v.output[0])
}

func (p *fidelityProvider) generate(c *gfx.CommandList, d TemporalDispatch) error {
	v := p.views[d.View]
	if v == nil || v.failed || v.f.Reset != 0 || v.f.Index < 2 {
		return fmt.Errorf("render: missing FSR 3 history")
	}
	return p.draw(c, d, 4, d.Output, v.output[1])
}
