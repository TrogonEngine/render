// Package null is the GPU backend that does no GPU work (§6 render/null).
//
// It implements [gfx.Device] with no driver: objects are bookkeeping
// entries, submissions are validated and counted, and readback returns
// zeroed pixels. The renderer runs on it unchanged, so the engine's tests
// run on machines with no GPU. Counters and the last submitted command list
// let tests check what the renderer recorded.
package null

import (
	"errors"
	"fmt"
	"slices"
	"sync"

	"github.com/trogonengine/core"
	"github.com/trogonengine/core/contracts/gfx"
)

// Config configures a null device.
type Config struct {
	// Lag is how many submissions the simulated GPU stays behind: with Lag
	// 2, Completed trails the newest submission by 2 until Wait is called.
	// 0 means every submission completes at once.
	Lag int
	// Limits are reported in Caps. Zero means the WebGPU baseline.
	Limits gfx.Limits
	// SurfaceWidth and SurfaceHeight give the device a pretend window
	// surface of that size in BGRA8Unorm (see [gfx.SurfaceDevice]). Zero,
	// the default, is a surface with no image, like a minimized window.
	// Change it with [Device.SetSurfaceSize].
	SurfaceWidth, SurfaceHeight uint32
	// Features are reported in Caps.
	Features gfx.Features
	// RejectShader, when set, is asked about every shader source; a
	// non-nil error fails CreateShader, as a backend's WGSL validation
	// would. Tests use it to feed the renderer bad WGSL.
	RejectShader func(wgsl string) error
}

type object struct {
	label                 string
	size                  uint64 // buffers; bytes of textures
	w, h                  uint32 // textures
	layers, mips, samples uint32
	format                gfx.TextureFormat
	usage                 gfx.TextureUsage
	bufUsage              gfx.BufferUsage
	compute               bool                // a compute pipeline
	arrays                []gfx.BindingLayout // of a bind-group layout: those with a Count
	tag                   gfx.MemoryTag
}

// Device is a null [gfx.Device]. It is safe for concurrent use.
type Device struct {
	mu        sync.Mutex
	cfg       Config
	caps      gfx.Caps
	objects   [gfx.NumResourceKinds]core.Arena[object]
	submitted gfx.SubmissionIndex
	waited    gfx.SubmissionIndex
	closed    bool
	stats     gfx.DeviceStats
	ops       [gfx.NumOps]uint64
	creates   [gfx.NumResourceKinds]uint64
	releases  [gfx.NumResourceKinds]uint64
	writes    uint64
	last      gfx.CommandList

	surfW, surfH uint32
	surface      uint64 // texture handle of the pretend swapchain image; 0 if none
	acquires     uint64
}

var (
	_ gfx.Device        = (*Device)(nil)
	_ gfx.SurfaceDevice = (*Device)(nil)
)

// New returns a null device.
func New(cfg Config) *Device {
	limits := cfg.Limits
	if limits == (gfx.Limits{}) {
		limits = gfx.BaselineLimits()
	}
	bindless := uint32(0)
	if cfg.Features.Has(gfx.FeatureBindlessTextures) {
		bindless = 1 << 16
	}
	return &Device{cfg: cfg, surfW: cfg.SurfaceWidth, surfH: cfg.SurfaceHeight, caps: gfx.Caps{
		Backend:    gfx.BackendNull,
		DeviceType: gfx.DeviceNone,
		Adapter:    "null",
		Driver:     "none",
		Limits:     limits,
		Features:   cfg.Features,

		MaxBindlessTextures: bindless,
	}}
}

// Caps implements [gfx.Device].
func (d *Device) Caps() gfx.Caps { return d.caps }

// SetSurfaceSize resizes the pretend window surface. 0 by 0 means no image,
// as for a minimized window.
func (d *Device) SetSurfaceSize(w, h uint32) {
	d.mu.Lock()
	defer d.mu.Unlock()
	d.surfW, d.surfH = w, h
}

// SurfaceFormat implements [gfx.SurfaceDevice]: BGRA8Unorm.
func (d *Device) SurfaceFormat() gfx.TextureFormat { return gfx.FormatBGRA8Unorm }

// AcquireSurface implements [gfx.SurfaceDevice]. The image is a texture the
// device owns; it is replaced when the size changes and never counts as a
// leak.
func (d *Device) AcquireSurface() (gfx.SurfaceTexture, bool, error) {
	d.mu.Lock()
	defer d.mu.Unlock()
	if d.closed {
		return gfx.SurfaceTexture{}, false, gfx.ErrClosed
	}
	if d.surfW == 0 || d.surfH == 0 {
		return gfx.SurfaceTexture{}, false, nil
	}
	tex := &d.objects[gfx.KindTexture]
	if o, ok := tex.Get(core.Handle[object](d.surface)); !ok || o.w != d.surfW || o.h != d.surfH {
		tex.Remove(core.Handle[object](d.surface))
		d.surface = uint64(tex.Insert(object{label: "surface", w: d.surfW, h: d.surfH, format: gfx.FormatBGRA8Unorm}))
	}
	d.acquires++
	return gfx.SurfaceTexture{Texture: gfx.TextureID(d.surface), Width: d.surfW, Height: d.surfH,
		Format: gfx.FormatBGRA8Unorm}, true, nil
}

func (d *Device) create(kind gfx.ResourceKind, o object) (uint64, error) {
	d.mu.Lock()
	defer d.mu.Unlock()
	if d.closed {
		return 0, gfx.ErrClosed
	}
	d.creates[kind]++
	if kind == gfx.KindBuffer || kind == gfx.KindTexture {
		d.stats.Memory[o.tag] += o.size
	}
	return uint64(d.objects[kind].Insert(o)), nil
}

func (d *Device) get(kind gfx.ResourceKind, id uint64) (*object, error) {
	o, ok := d.objects[kind].Get(core.Handle[object](id))
	if !ok {
		return nil, fmt.Errorf("%w: %s", gfx.ErrInvalidHandle, gfx.Resource{Kind: kind, ID: id})
	}
	return o, nil
}

// CreateBuffer implements [gfx.Device].
func (d *Device) CreateBuffer(desc *gfx.BufferDesc) (gfx.BufferID, error) {
	if desc.Size == 0 || desc.Size%4 != 0 {
		return 0, fmt.Errorf("null: buffer %q: size %d is not a positive multiple of 4", desc.Label, desc.Size)
	}
	id, err := d.create(gfx.KindBuffer, object{label: desc.Label, size: desc.Size, bufUsage: desc.Usage, tag: desc.Tag})
	return gfx.BufferID(id), err
}

// WriteBuffer implements [gfx.Device].
func (d *Device) WriteBuffer(b gfx.BufferID, offset uint64, data []byte) error {
	d.mu.Lock()
	defer d.mu.Unlock()
	if d.closed {
		return gfx.ErrClosed
	}
	o, err := d.get(gfx.KindBuffer, uint64(b))
	if err != nil {
		return err
	}
	if offset%4 != 0 || len(data)%4 != 0 || offset+uint64(len(data)) > o.size {
		return fmt.Errorf("null: WriteBuffer(%q): %d bytes at %d do not fit %d bytes or are unaligned",
			o.label, len(data), offset, o.size)
	}
	d.writes++
	return nil
}

// CreateTexture implements [gfx.Device].
func (d *Device) CreateTexture(desc *gfx.TextureDesc) (gfx.TextureID, error) {
	if desc.Width == 0 || desc.Height == 0 || desc.Format == gfx.FormatUndefined {
		return 0, fmt.Errorf("null: texture %q: zero size or no format", desc.Label)
	}
	if !d.caps.Features.Samples(desc.Format) {
		return 0, fmt.Errorf("%w: texture %q: %s needs %s", gfx.ErrUnsupported, desc.Label, desc.Format, compressionFeature(desc.Format))
	}
	id, err := d.create(gfx.KindTexture, object{label: desc.Label, w: desc.Width, h: desc.Height,
		samples: max(desc.SampleCount, 1), layers: desc.LayerCount(), mips: desc.MipCount(), format: desc.Format, usage: desc.Usage,
		size: desc.Bytes(), tag: desc.Tag})
	return gfx.TextureID(id), err
}

// WriteTexture implements [gfx.Device]. It checks the level and size.
func (d *Device) WriteTexture(t gfx.TextureID, mip, layer uint32, data []byte) error {
	d.mu.Lock()
	defer d.mu.Unlock()
	if d.closed {
		return gfx.ErrClosed
	}
	o, err := d.get(gfx.KindTexture, uint64(t))
	if err != nil {
		return err
	}
	if mip >= o.mips || layer >= o.layers || o.usage&gfx.TextureCopyDst == 0 {
		return fmt.Errorf("null: WriteTexture(%q): mip %d layer %d of %d/%d, usage %b", o.label, mip, layer, o.mips, o.layers, o.usage)
	}
	if want := gfx.LevelBytes(o.format, o.w, o.h, mip); uint64(len(data)) != want {
		return fmt.Errorf("null: WriteTexture(%q) mip %d: %d bytes, want %d", o.label, mip, len(data), want)
	}
	d.writes++
	return nil
}

// CreateSampler implements [gfx.Device].
func (d *Device) CreateSampler(desc *gfx.SamplerDesc) (gfx.SamplerID, error) {
	id, err := d.create(gfx.KindSampler, object{label: desc.Label})
	return gfx.SamplerID(id), err
}

// CreateShader implements [gfx.Device].
func (d *Device) CreateShader(desc *gfx.ShaderDesc) (gfx.ShaderID, error) {
	if desc.WGSL == "" {
		return 0, fmt.Errorf("null: shader %q: empty source", desc.Label)
	}
	if d.cfg.RejectShader != nil {
		if err := d.cfg.RejectShader(desc.WGSL); err != nil {
			return 0, fmt.Errorf("null: shader %q: %w", desc.Label, err)
		}
	}
	id, err := d.create(gfx.KindShader, object{label: desc.Label})
	return gfx.ShaderID(id), err
}

// CreateBindGroupLayout implements [gfx.Device].
func (d *Device) CreateBindGroupLayout(desc *gfx.BindGroupLayoutDesc) (gfx.BindGroupLayoutID, error) {
	var arrays []gfx.BindingLayout
	textures := uint64(0)
	for _, e := range desc.Entries {
		if e.Count == 0 {
			continue
		}
		if !d.caps.Features.Has(gfx.FeatureBindlessTextures) {
			return 0, fmt.Errorf("%w: bind-group layout %q: an array of textures", gfx.ErrUnsupported, desc.Label)
		}
		if e.Type != gfx.BindingTexture {
			return 0, fmt.Errorf("null: bind-group layout %q: array binding %d is not a sampled texture", desc.Label, e.Binding)
		}
		arrays = append(arrays, e)
		textures += uint64(e.Count)
	}
	if textures > uint64(d.caps.MaxBindlessTextures) {
		return 0, fmt.Errorf("null: bind-group layout %q: %d textures in arrays, and the most is %d", desc.Label, textures, d.caps.MaxBindlessTextures)
	}
	id, err := d.create(gfx.KindBindGroupLayout, object{label: desc.Label, arrays: arrays})
	return gfx.BindGroupLayoutID(id), err
}

// CreatePipeline implements [gfx.Device]. It checks that the handles it
// refers to exist.
func (d *Device) CreatePipeline(desc *gfx.PipelineDesc) (gfx.PipelineID, error) {
	d.mu.Lock()
	_, err := d.get(gfx.KindShader, uint64(desc.Shader))
	for _, l := range desc.BindGroupLayouts {
		if err == nil {
			_, err = d.get(gfx.KindBindGroupLayout, uint64(l))
		}
	}
	d.mu.Unlock()
	if err != nil {
		return 0, fmt.Errorf("null: pipeline %q: %w", desc.Label, err)
	}
	id, err := d.create(gfx.KindPipeline, object{label: desc.Label})
	return gfx.PipelineID(id), err
}

// CreateComputePipeline implements [gfx.Device].
func (d *Device) CreateComputePipeline(desc *gfx.ComputePipelineDesc) (gfx.PipelineID, error) {
	d.mu.Lock()
	_, err := d.get(gfx.KindShader, uint64(desc.Shader))
	for _, l := range desc.BindGroupLayouts {
		if err == nil {
			_, err = d.get(gfx.KindBindGroupLayout, uint64(l))
		}
	}
	d.mu.Unlock()
	if err == nil && desc.Entry == "" {
		err = errors.New("no entry point")
	}
	if err != nil {
		return 0, fmt.Errorf("null: compute pipeline %q: %w", desc.Label, err)
	}
	id, err := d.create(gfx.KindPipeline, object{label: desc.Label, compute: true})
	return gfx.PipelineID(id), err
}

// CreateBindGroup implements [gfx.Device].
func (d *Device) CreateBindGroup(desc *gfx.BindGroupDesc) (gfx.BindGroupID, error) {
	d.mu.Lock()
	layout, err := d.get(gfx.KindBindGroupLayout, uint64(desc.Layout))
	if err == nil {
		err = d.checkArrays(layout.arrays, desc.Arrays)
	}
	for _, e := range desc.Entries {
		if err != nil {
			break
		}
		switch {
		case e.Texture != 0:
			err = d.checkSampled(e.Texture)
		case e.Sampler != 0:
			_, err = d.get(gfx.KindSampler, uint64(e.Sampler))
		default:
			_, err = d.get(gfx.KindBuffer, uint64(e.Buffer))
		}
	}
	d.mu.Unlock()
	if err != nil {
		return 0, fmt.Errorf("null: bind group %q: %w", desc.Label, err)
	}
	id, err := d.create(gfx.KindBindGroup, object{label: desc.Label})
	return gfx.BindGroupID(id), err
}

// checkSampled reports why a bind group cannot hold the texture. d.mu is held.
func (d *Device) checkSampled(id gfx.TextureID) error {
	o, err := d.get(gfx.KindTexture, uint64(id))
	if err == nil && o.usage&gfx.TextureSampled == 0 {
		err = fmt.Errorf("texture %q is not sampled", o.label)
	}
	return err
}

// checkArrays checks that a bind group fills each array of its layout once,
// with textures it can hold. d.mu is held.
func (d *Device) checkArrays(layout []gfx.BindingLayout, arrays []gfx.TextureArray) error {
	if len(arrays) != len(layout) {
		return fmt.Errorf("%d texture arrays, and the layout has %d", len(arrays), len(layout))
	}
	for _, want := range layout {
		i := slices.IndexFunc(arrays, func(a gfx.TextureArray) bool { return a.Binding == want.Binding })
		if i < 0 {
			return fmt.Errorf("nothing for the array at binding %d", want.Binding)
		}
		textures := arrays[i].Textures
		if len(textures) == 0 || uint64(len(textures)) > uint64(want.Count) {
			return fmt.Errorf("%d textures for the array at binding %d, want 1 to %d", len(textures), want.Binding, want.Count)
		}
		for place, id := range textures {
			if err := d.checkSampled(id); err != nil {
				return fmt.Errorf("place %d of the array at binding %d: %w", place, want.Binding, err)
			}
		}
	}
	return nil
}

// Bytes implements [gfx.Device].
func (d *Device) Bytes(r gfx.Resource) uint64 {
	if r.Kind != gfx.KindBuffer && r.Kind != gfx.KindTexture || r.ID == d.surface && r.Kind == gfx.KindTexture {
		return 0
	}
	d.mu.Lock()
	defer d.mu.Unlock()
	if o, ok := d.objects[r.Kind].Get(core.Handle[object](r.ID)); ok {
		return o.size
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
	if r.Kind <= gfx.KindInvalid || r.Kind >= gfx.NumResourceKinds {
		return fmt.Errorf("%w: release %s", gfx.ErrInvalidHandle, r)
	}
	o, ok := d.objects[r.Kind].Get(core.Handle[object](r.ID))
	if !ok || r.ID == d.surface && r.Kind == gfx.KindTexture {
		return fmt.Errorf("%w: release %s", gfx.ErrInvalidHandle, r)
	}
	if r.Kind == gfx.KindBuffer || r.Kind == gfx.KindTexture {
		d.stats.Memory[o.tag] -= o.size
	}
	d.objects[r.Kind].Remove(core.Handle[object](r.ID))
	d.releases[r.Kind]++
	return nil
}

// Submit implements [gfx.Device]. It checks pass nesting and that every
// handle the commands use is alive, counts the commands, and keeps a copy
// of l for [Device.LastSubmit].
func (d *Device) Submit(l *gfx.CommandList) (gfx.SubmissionIndex, error) {
	d.mu.Lock()
	defer d.mu.Unlock()
	if d.closed {
		return 0, gfx.ErrClosed
	}
	if err := d.validate(l); err != nil {
		return 0, err
	}
	for i := range l.Cmds {
		d.ops[l.Cmds[i].Op]++
		if op := l.Cmds[i].Op; op == gfx.OpDraw || op == gfx.OpDrawIndexed || op == gfx.OpDrawIndirect || op == gfx.OpDrawIndexedIndirect {
			d.stats.Draws++
		}
	}
	d.stats.Commands += uint64(len(l.Cmds))
	d.stats.Submits++
	d.last.Passes = append(d.last.Passes[:0], l.Passes...)
	d.last.Cmds = append(d.last.Cmds[:0], l.Cmds...)
	d.submitted++
	return d.submitted, nil
}

func (d *Device) validate(l *gfx.CommandList) error {
	inPass, compute := false, false
	for i, c := range l.Cmds {
		var err error
		switch c.Op {
		case gfx.OpBeginCompute:
			if inPass {
				return fmt.Errorf("null: command %d: BeginCompute inside a pass", i)
			}
			inPass, compute = true, true
		case gfx.OpBeginPass:
			if inPass {
				return fmt.Errorf("null: command %d: BeginPass inside a pass", i)
			}
			compute = false
			if int(c.Index) >= len(l.Passes) {
				return fmt.Errorf("null: command %d: pass index %d out of range", i, c.Index)
			}
			inPass = true
			p := &l.Passes[c.Index]
			if p.Color.Target == 0 && !p.HasDepth {
				return fmt.Errorf("null: command %d: pass %q has no colour and no depth target", i, p.Label)
			}
			var cw, ch, dw, dh uint32
			if p.Color.Target != 0 {
				cw, ch, err = d.attachment(p.Color.Target, p.Color.Layer, p.Color.Mip, false, p.Width, p.Height)
			}
			if err == nil && p.Color.Resolve != 0 {
				if p.Color.Target == 0 {
					return fmt.Errorf("null: missing multisample source")
				}
				var rw, rh uint32
				rw, rh, err = d.attachment(p.Color.Resolve, 0, 0, false, p.Width, p.Height)
				if err == nil {
					src, _ := d.get(gfx.KindTexture, uint64(p.Color.Target))
					dst, _ := d.get(gfx.KindTexture, uint64(p.Color.Resolve))
					if src.samples < 2 || dst.samples > 1 || src.format != dst.format || rw != cw || rh != ch {
						return fmt.Errorf("null: incompatible resolve targets")
					}
				}
			}
			if err == nil && p.HasDepth {
				dw, dh, err = d.attachment(p.Depth.Target, p.Depth.Layer, 0, true, p.Width, p.Height)
			}
			if err == nil && p.Color.Target != 0 && p.HasDepth {
				color, _ := d.get(gfx.KindTexture, uint64(p.Color.Target))
				depth, _ := d.get(gfx.KindTexture, uint64(p.Depth.Target))
				if color.samples != depth.samples {
					return fmt.Errorf("null: pass %q has different colour and depth sample counts", p.Label)
				}
				if cw != dw || ch != dh {
					err = fmt.Errorf("pass %q has a %dx%d colour and a %dx%d depth attachment", p.Label, cw, ch, dw, dh)
				}
			}
			if err == nil && (p.Width == 0) != (p.Height == 0) {
				err = fmt.Errorf("pass %q has a drawn area of %dx%d", p.Label, p.Width, p.Height)
			}
			if err == nil && p.ShadingRate != 0 {
				_, err = d.get(gfx.KindTexture, uint64(p.ShadingRate))
			}
		case gfx.OpEndPass:
			if !inPass {
				return fmt.Errorf("null: command %d: EndPass outside a pass", i)
			}
			inPass = false
		default:
			if !inPass {
				return fmt.Errorf("null: command %d: %s outside a pass", i, c.Op)
			}
			renderOnly := c.Op == gfx.OpSetVertexBuffer || c.Op == gfx.OpSetIndexBuffer || c.Op == gfx.OpDraw ||
				c.Op == gfx.OpDrawIndexed || c.Op == gfx.OpDrawIndirect || c.Op == gfx.OpDrawIndexedIndirect || c.Op == gfx.OpSetShadingRate
			computeOnly := c.Op == gfx.OpDispatch || c.Op == gfx.OpDispatchIndirect
			if compute && renderOnly || !compute && computeOnly {
				kind := "render"
				if compute {
					kind = "compute"
				}
				return fmt.Errorf("null: command %d: %s in a %s pass", i, c.Op, kind)
			}
			switch c.Op {
			case gfx.OpSetPipeline:
				var o *object
				if o, err = d.get(gfx.KindPipeline, c.ID); err == nil && o.compute != compute {
					err = fmt.Errorf("pipeline %q is the wrong kind for this pass", o.label)
				}
			case gfx.OpSetBindGroup:
				_, err = d.get(gfx.KindBindGroup, c.ID)
			case gfx.OpSetVertexBuffer, gfx.OpSetIndexBuffer:
				_, err = d.get(gfx.KindBuffer, c.ID)
			case gfx.OpDrawIndirect, gfx.OpDrawIndexedIndirect, gfx.OpDispatchIndirect:
				var o *object
				if o, err = d.get(gfx.KindBuffer, c.ID); err == nil && o.bufUsage&gfx.BufferIndirect == 0 {
					err = fmt.Errorf("buffer %q has no indirect usage", o.label)
				} else if err == nil && c.Offset%4 != 0 {
					err = fmt.Errorf("indirect offset %d is not a multiple of 4", c.Offset)
				} else if err == nil && c.Count > 1 && !d.caps.Features.Has(gfx.FeatureMultiDrawIndirect) {
					err = fmt.Errorf("%d indirect draws in one command without FeatureMultiDrawIndirect", c.Count)
				}
			case gfx.OpSetShadingRate:
				if c.Index > 255 || !gfx.ShadingRate(c.Index).Valid() || !d.caps.Features.Has(gfx.FeatureVariableRateShading) {
					err = fmt.Errorf("%w: shading rate %d", gfx.ErrUnsupported, c.Index)
				}
			case gfx.OpDraw, gfx.OpDrawIndexed, gfx.OpDispatch:
			default:
				return fmt.Errorf("null: command %d: unknown op %d", i, c.Op)
			}
		}
		if err != nil {
			return fmt.Errorf("null: command %d (%s): %w", i, c.Op, err)
		}
	}
	if inPass {
		return errors.New("null: command list ends inside a pass")
	}
	return nil
}

// attachment checks that t can be rendered into at layer and mip, in its
// top-left w by h pixels (0 by 0: all of it), and returns its size there.
func (d *Device) attachment(t gfx.TextureID, layer, mip uint32, depth bool, w, h uint32) (uint32, uint32, error) {
	o, err := d.get(gfx.KindTexture, uint64(t))
	if err != nil {
		return 0, 0, err
	}
	aw, ah := max(o.w>>mip, 1), max(o.h>>mip, 1)
	if uint64(t) == d.surface {
		if w > aw || h > ah {
			return 0, 0, fmt.Errorf("pass draws %dx%d into the %dx%d surface", w, h, aw, ah)
		}
		return aw, ah, nil
	}
	switch {
	case o.usage&gfx.TextureRenderTarget == 0:
		err = fmt.Errorf("texture %q is not a render target", o.label)
	case layer >= o.layers || mip >= o.mips:
		err = fmt.Errorf("texture %q has no layer %d mip %d", o.label, layer, mip)
	case depth != o.format.IsDepth():
		err = fmt.Errorf("texture %q (%s) attached as depth=%v", o.label, o.format, depth)
	case w > aw || h > ah:
		err = fmt.Errorf("pass draws %dx%d into texture %q of %dx%d", w, h, o.label, aw, ah)
	}
	return aw, ah, err
}

// Completed implements [gfx.Device].
func (d *Device) Completed() gfx.SubmissionIndex {
	d.mu.Lock()
	defer d.mu.Unlock()
	return d.completedLocked()
}

func (d *Device) completedLocked() gfx.SubmissionIndex {
	c := gfx.SubmissionIndex(0)
	if lag := gfx.SubmissionIndex(d.cfg.Lag); d.submitted > lag {
		c = d.submitted - lag
	}
	return max(c, d.waited)
}

// Wait implements [gfx.Device]. The simulated GPU finishes everything up
// to i at once.
func (d *Device) Wait(i gfx.SubmissionIndex) error {
	d.mu.Lock()
	defer d.mu.Unlock()
	if i > d.submitted {
		return fmt.Errorf("null: Wait(%d): only %d submitted", i, d.submitted)
	}
	d.waited = max(d.waited, i)
	return nil
}

// ReadTexture implements [gfx.Device]. The pixels are zero.
func (d *Device) ReadTexture(t gfx.TextureID, dst []byte) error {
	return d.ReadTextureRegion(t, 0, 0, dst)
}

// ReadTextureRegion implements [gfx.Device]; a w and h of 0 read the whole
// texture. The pixels are zero.
func (d *Device) ReadTextureRegion(t gfx.TextureID, w, h uint32, dst []byte) error {
	d.mu.Lock()
	defer d.mu.Unlock()
	if d.closed {
		return gfx.ErrClosed
	}
	o, err := d.get(gfx.KindTexture, uint64(t))
	if err != nil {
		return err
	}
	bpp := o.format.BytesPerPixel()
	if bpp == 0 || o.format.IsDepth() || o.layers > 1 {
		return fmt.Errorf("%w: readback of format %d", gfx.ErrUnsupported, o.format)
	}
	if w == 0 && h == 0 {
		w, h = o.w, o.h
	}
	if w == 0 || h == 0 || w > o.w || h > o.h {
		return fmt.Errorf("null: read %dx%d of %q, which is %dx%d", w, h, o.label, o.w, o.h)
	}
	if n := int(w) * int(h) * bpp; len(dst) != n {
		return fmt.Errorf("null: ReadTexture(%q): dst has %d bytes, want %d", o.label, len(dst), n)
	}
	clear(dst)
	d.waited = d.submitted
	return nil
}

// Stats implements [gfx.Device].
func (d *Device) Stats() gfx.DeviceStats {
	d.mu.Lock()
	defer d.mu.Unlock()
	s := d.stats
	s.DriverCalls = 0
	s.Live = d.liveLocked()
	return s
}

// liveLocked counts the live objects, leaving out the pretend swapchain
// image, which the device owns.
func (d *Device) liveLocked() gfx.HandleCounts {
	var live gfx.HandleCounts
	for k := range live {
		live[k] = d.objects[k].Len()
	}
	if d.objects[gfx.KindTexture].Contains(core.Handle[object](d.surface)) {
		live[gfx.KindTexture]--
	}
	return live
}

// Counts are the null device's call counters.
type Counts struct {
	Ops      [gfx.NumOps]uint64           // commands submitted, by opcode
	Creates  [gfx.NumResourceKinds]uint64 // objects created, by kind
	Releases [gfx.NumResourceKinds]uint64 // objects released, by kind
	Writes   uint64                       // WriteBuffer calls
	Live     gfx.HandleCounts             // objects alive now
	Pending  gfx.SubmissionIndex          // submissions not yet completed
}

// Counts returns the call counters.
func (d *Device) Counts() Counts {
	d.mu.Lock()
	defer d.mu.Unlock()
	c := Counts{Ops: d.ops, Creates: d.creates, Releases: d.releases, Writes: d.writes}
	c.Live = d.liveLocked()
	c.Pending = d.submitted - d.completedLocked()
	return c
}

// LastSubmit returns a copy of the most recently submitted command list.
func (d *Device) LastSubmit() gfx.CommandList {
	d.mu.Lock()
	defer d.mu.Unlock()
	return gfx.CommandList{
		Passes: append([]gfx.RenderPassDesc(nil), d.last.Passes...),
		Cmds:   append([]gfx.Command(nil), d.last.Cmds...),
	}
}

// Label returns the label an object was created with, or "" if r is not
// alive.
func (d *Device) Label(r gfx.Resource) string {
	d.mu.Lock()
	defer d.mu.Unlock()
	if r.Kind <= gfx.KindInvalid || r.Kind >= gfx.NumResourceKinds {
		return ""
	}
	if o, ok := d.objects[r.Kind].Get(core.Handle[object](r.ID)); ok {
		return o.label
	}
	return ""
}

// Close implements [gfx.Device].
func (d *Device) Close() error {
	d.mu.Lock()
	defer d.mu.Unlock()
	if d.closed {
		return nil
	}
	d.closed = true
	d.objects[gfx.KindTexture].Remove(core.Handle[object](d.surface))
	var live gfx.HandleCounts
	for k := range live {
		live[k] = d.objects[k].Len()
		d.objects[k] = core.Arena[object]{}
	}
	if live.Total() != 0 {
		return fmt.Errorf("%w: %s", gfx.ErrLeakedHandles, live)
	}
	return nil
}

// Plugin provides [gfx.CapDevice] with a null device. Its Init stores the
// device as the App's [gfx.Device] resource; Shutdown closes it.
type Plugin struct {
	core.BasePlugin
	Config Config
	dev    *Device
}

// NewPlugin returns a plugin that opens a null device with cfg.
func NewPlugin(cfg Config) *Plugin { return &Plugin{Config: cfg} }

// ID implements [core.Plugin].
func (*Plugin) ID() string { return "render.null" }

// Provides implements [core.Plugin].
func (*Plugin) Provides() []core.Capability { return []core.Capability{gfx.CapDevice} }

// Init opens the device.
func (p *Plugin) Init(app *core.App) error {
	p.dev = New(p.Config)
	app.SetResource[gfx.Device](p.dev)
	return nil
}

// Shutdown closes the device. It fails with [gfx.ErrLeakedHandles] if
// objects are still alive.
func (p *Plugin) Shutdown(app *core.App) error {
	app.RemoveResource[gfx.Device]()
	return p.dev.Close()
}

// Device returns the device after Init, for tests.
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
