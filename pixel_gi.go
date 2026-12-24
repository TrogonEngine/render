package render

import (
	"fmt"

	"github.com/go-gl/mathgl/mgl32"

	"github.com/trogonengine/core/contracts/gfx"
)

// Per-pixel indirect diffuse light (Config.PixelGI). While rays are traced,
// a compute pass follows one diffuse path per cell of a half-resolution
// grid. Filter passes accumulate the light over frames and smooth it, and a
// fullscreen pass stores it for the surface shaders in two bands below the
// view's reflections. It replaces the ambient term, which otherwise comes
// from the sky or an irradiance volume.

const (
	// The buffer's layout is in shaders/pixel_gi_data.wgsl.
	pixelGIHeader    = 64 * 4
	pixelGICellBytes = 20 * 4
	pixelGIBands     = 3 // reflections, light and its gradient
	// pixelGIFrames is how long the light accumulates (PG_FRAMES), and how
	// many frames an unchanged view keeps drawing.
	pixelGIFrames = 32
)

// pixelGIPipelines are shared by every view. A native trace pipeline goes
// with the device's ray scene layout.
type pixelGIPipelines struct {
	trace  [2]gfx.PipelineID // portable, native
	filter [5]gfx.PipelineID // cs_accumulate, then the smoothing passes
	failed bool
	warned bool
}

// pixelGITargets is a view's working memory and history.
type pixelGITargets struct {
	buf             gfx.BufferID
	trace           [2]rayTraceGroup
	filter, resolve gfx.BindGroupID
	on              bool
	flip            uint32
	last, next      pixelGICamera
	header          [pixelGIHeader]byte
}

// pixelGICamera is the raster camera of a frame, with its jitter.
type pixelGICamera struct {
	frame          uint64
	viewProj, view mgl32.Mat4
	origin         [3]float64
	w, h           uint32
}

// PixelGI reports whether per-pixel indirect light is requested.
func (r *Renderer) PixelGI() bool { return r.cfg.PixelGI }

// SetPixelGI turns per-pixel indirect light on or off between frames.
func (r *Renderer) SetPixelGI(on bool) error {
	if err := r.optionAllowed("per-pixel indirect light"); err != nil {
		return err
	}
	if on != r.cfg.PixelGI {
		r.cfg.PixelGI = on
		r.invalidate()
	}
	return nil
}

// PixelGIActive reports whether the last frame traced per-pixel indirect
// light in view i. It is false without ray tracing, or on a device whose
// limits are too low for the view's size.
func (r *Renderer) PixelGIActive(i int) bool {
	return i >= 0 && i < len(r.views) && r.views[i].rtOn && r.views[i].indirect.on
}

func pixelGIBytes(w, h uint32) uint64 {
	return pixelGIHeader + ((uint64(w)+1)/2)*((uint64(h)+1)/2)*pixelGICellBytes
}

func (r *Renderer) checkPixelGI(t *viewTargets) error {
	l := &r.limits
	if n := pixelGIBytes(t.bw, t.bh); n > min(l.MaxBufferSize, l.MaxStorageBufferBindingSize) {
		return fmt.Errorf("%w: %dx%d needs %d bytes, storage capacity %d", gfx.ErrUnsupported, t.bw, t.bh, n, min(l.MaxBufferSize, l.MaxStorageBufferBindingSize))
	}
	if h := uint64(t.bh) * pixelGIBands; h > l.MaxTextureDimension2D {
		return fmt.Errorf("%w: %d rows exceed MaxTextureDimension2D %d", gfx.ErrUnsupported, h, l.MaxTextureDimension2D)
	}
	return nil
}

// rayProgram compiles a compute program, with the light extras or without.
func (r *Renderer) rayProgram(file string, native, extras bool) (gfx.ShaderID, error) {
	text, _ := builtinFile(file)
	src, err := expand(file, text, nil)
	if err != nil {
		return 0, err
	}
	code, err := preprocess(src.text, func(name string) bool { return native && name == "NATIVE_RAYS" || extras && name == lightSwitch })
	if err != nil {
		return 0, err
	}
	desc := gfx.ShaderDesc{Label: file, WGSL: code}
	var sh gfx.ShaderID
	if native {
		desc.WGSL = nativeRayPrefix + code
		sh, err = r.dev.CreateShader(&desc)
	} else {
		sh, err = createBuiltinShader(r.dev, &desc)
	}
	if err != nil {
		return 0, src.locate(err)
	}
	return sh, nil
}

func (r *Renderer) buildPixelGI() error {
	p := &r.pixelGI
	native := r.rt.native.active
	idx := 0
	groups := []gfx.BindGroupLayoutID{r.lay.frame, r.lay.rtCompute}
	if native {
		idx = 1
		groups = append(groups, r.rt.native.layout)
	}
	if p.trace[idx] == 0 {
		if err := r.checkWorkgroup("per-pixel indirect light", 8, 8); err != nil {
			return err
		}
		sh, err := r.rayProgram("pixel_gi.wgsl", native, false)
		if err != nil {
			return err
		}
		defer r.Defer(sh.Resource())
		if p.trace[idx], err = r.dev.CreateComputePipeline(&gfx.ComputePipelineDesc{Label: "pixel_gi.trace", Shader: sh,
			Entry: "cs_indirect", BindGroupLayouts: groups}); err != nil {
			return err
		}
	}
	if p.filter[len(p.filter)-1] != 0 {
		return nil
	}
	sh, err := r.rayProgram("pixel_gi_filter.wgsl", false, false)
	if err != nil {
		return err
	}
	defer r.Defer(sh.Resource())
	for i, entry := range [...]string{"cs_accumulate", "cs_smooth1", "cs_smooth2", "cs_smooth4", "cs_smooth8"} {
		if p.filter[i] != 0 {
			continue
		}
		if p.filter[i], err = r.dev.CreateComputePipeline(&gfx.ComputePipelineDesc{Label: "pixel_gi." + entry, Shader: sh,
			Entry: entry, BindGroupLayouts: []gfx.BindGroupLayoutID{r.lay.frame, r.lay.pixelGI}}); err != nil {
			return err
		}
	}
	return nil
}

func (p *pixelGIPipelines) free(r *Renderer) {
	for _, id := range append(p.trace[:], p.filter[:]...) {
		r.Defer(id.Resource())
	}
	*p = pixelGIPipelines{}
}

// preparePixelGI makes or drops the view's working memory before its frame
// uniform is filled. A failure leaves the usual ambient light.
func (r *Renderer) preparePixelGI(t *viewTargets, i int) error {
	g := &t.indirect
	g.on = false
	if !r.cfg.PixelGI || !r.rt.on || t.path.mode == gfx.TracedFull || r.pixelGI.failed {
		if g.buf == 0 {
			return nil
		}
		g.free(r)
		return r.reflectionTarget(t, fmt.Sprintf("view%d", i), 1)
	}
	if err := r.checkPixelGI(t); err != nil {
		if !r.pixelGI.warned {
			r.pixelGI.warned = true
			r.log.Warn("render: per-pixel indirect light is off for this view", "err", err)
		}
		return nil // a new size starts without a buffer
	}
	if err := r.buildPixelGI(); err != nil {
		r.pixelGI.failed = true
		r.log.Error("render: per-pixel indirect light is off", "err", err)
		return nil
	}
	if g.buf == 0 {
		if err := r.pixelGITargets(t, fmt.Sprintf("view%d", i)); err != nil {
			g.free(r)
			return err
		}
	}
	g.on = true
	return nil
}

func (r *Renderer) pixelGITargets(t *viewTargets, label string) error {
	g := &t.indirect
	if err := r.reflectionTarget(t, label, pixelGIBands); err != nil {
		return err
	}
	var err error
	if g.buf, err = r.dev.CreateBuffer(&gfx.BufferDesc{Label: label + ".pixel_gi", Size: pixelGIBytes(t.bw, t.bh),
		Usage: gfx.BufferStorage | gfx.BufferCopyDst, Tag: gfx.MemRenderTarget}); err != nil {
		return err
	}
	fb := pixelGiComputeBindings{PgData: g.buf, PgDepth: t.depth}
	if g.filter, err = r.dev.CreateBindGroup(&gfx.BindGroupDesc{Label: label + ".pixel_gi_filter", Layout: r.lay.pixelGI,
		Entries: fb.entries()}); err != nil {
		return err
	}
	rb := rtResolvePassBindings{RtResult: g.buf, RtResolveDepth: t.depth}
	g.resolve, err = r.dev.CreateBindGroup(&gfx.BindGroupDesc{Label: label + ".pixel_gi_resolve", Layout: r.lay.rtResolvePass,
		Entries: rb.entries()})
	return err
}

// reflectionTarget replaces the view's reflection texture by one of the
// given number of bands, and the groups that bind it.
func (r *Renderer) reflectionTarget(t *viewTargets, label string, bands uint32) error {
	tex, err := r.dev.CreateTexture(&gfx.TextureDesc{Label: label + ".rt_reflections", Width: t.bw, Height: t.bh * bands,
		Format: hdrFormat, Usage: gfx.TextureRenderTarget | gfx.TextureSampled, Tag: gfx.MemRenderTarget})
	if err != nil {
		return err
	}
	group, err := r.litGroup(label, t.ao, &t.lb, tex)
	if err != nil {
		_ = r.dev.Release(tex.Resource())
		return err
	}
	for _, res := range []gfx.Resource{t.rtRefl.Resource(), t.litGroup.Resource(), t.rtTrace[0].id.Resource(), t.rtTrace[1].id.Resource()} {
		r.Defer(res)
	}
	t.rtRefl, t.litGroup, t.transparentGroup = tex, group, 0
	t.rtTrace = [2]rayTraceGroup{}
	return nil
}

func (g *pixelGITargets) free(r *Renderer) {
	for _, id := range []gfx.BindGroupID{g.trace[0].id, g.trace[1].id, g.filter, g.resolve} {
		r.Defer(id.Resource())
	}
	r.Defer(g.buf.Resource())
	*g = pixelGITargets{}
}

// upload writes the header for this frame, whose uniform is filled.
func (g *pixelGITargets) upload(r *Renderer, t *viewTargets, v *gfx.View) error {
	if !g.on {
		return nil
	}
	frame := r.stats.Frames + 1
	g.next = pixelGICamera{frame: frame, viewProj: r.frame.ViewProj, view: r.frame.View, origin: v.Lens.Origin, w: t.w, h: t.h}
	g.flip = 1 - g.flip
	last := &g.last
	b := &g.header
	clear(b[:])
	for i, x := range []uint32{(t.w + 1) / 2, (t.h + 1) / 2, (last.w + 1) / 2, (last.h + 1) / 2, uint32(frame), 0, g.flip,
		((t.bw + 1) / 2) * ((t.bh + 1) / 2)} {
		putU32(b[i*4:], x)
	}
	if last.frame != 0 && last.frame+1 == frame && !v.Lens.Cut {
		putU32(b[5*4:], 1)
		putFloats(b[8*4:], []float32{float32(last.w), float32(last.h)})
		o := v.Lens.Origin
		shift := mgl32.Translate3D(float32(o[0]-last.origin[0]), float32(o[1]-last.origin[1]), float32(o[2]-last.origin[2]))
		clip, view := last.viewProj.Mul4(shift), last.view.Mul4(shift)
		for i := range 4 {
			row := clip.Row(i)
			putFloats(b[(16+4*i)*4:], row[:])
		}
		row := view.Row(2)
		putFloats(b[32*4:], row[:])
	}
	return r.dev.WriteBuffer(g.buf, 0, b[:])
}

// finish keeps this frame as history if it reached the device complete.
func (g *pixelGITargets) finish(frame uint64, complete bool) {
	if g.on && complete && g.next.frame == frame {
		g.last = g.next
	} else {
		g.last = pixelGICamera{}
	}
}

// encode records the compute stages, before the reflections are resolved.
func (g *pixelGITargets) encode(ctx *gfx.PassContext, r *Renderer, t *viewTargets) error {
	group, err := r.rayGroup(t, &g.trace, g.buf, r.shared.envSpec)
	if err != nil {
		return err
	}
	c := ctx.Cmds
	x, y := ((t.w+1)/2+7)/8, ((t.h+1)/2+7)/8
	c.BeginCompute()
	pipe := r.pixelGI.trace[0]
	if r.rt.native.active {
		pipe = r.pixelGI.trace[1]
	}
	c.SetPipeline(r.rayPipeline(pipe, "pixel_gi.wgsl", "cs_indirect", r.rt.native.active))
	c.SetBindGroup(0, ctx.FrameGroup)
	c.SetBindGroup(1, group)
	if r.rt.native.active {
		c.SetBindGroup(2, r.rt.native.group)
	}
	c.Dispatch(x, y, 1)
	c.EndPass()
	for _, pipe := range r.pixelGI.filter {
		c.BeginCompute()
		c.SetPipeline(pipe)
		c.SetBindGroup(0, ctx.FrameGroup)
		c.SetBindGroup(1, g.filter)
		c.Dispatch(x, y, 1)
		c.EndPass()
	}
	return nil
}

// encodeResolve draws the bands after the reflections pass, which clears
// them: until the pipeline is built, surfaces find no traced light there.
func (g *pixelGITargets) encodeResolve(ctx *gfx.PassContext, r *Renderer, t *viewTargets) error {
	pipe, ok, failed := r.ready(fullscreenKey(pixelGIResolve, 0, hdrFormat))
	if failed {
		return errBuiltinFailed
	}
	if !ok {
		return nil
	}
	c := ctx.Cmds
	c.BeginPass(gfx.RenderPassDesc{Label: "pixel_gi.resolve", Color: gfx.ColorAttachment{Target: t.rtRefl, Load: gfx.LoadKeep},
		Width: t.w, Height: 2*t.bh + t.h})
	c.SetPipeline(pipe)
	c.SetBindGroup(0, ctx.FrameGroup)
	c.SetBindGroup(1, g.resolve)
	c.Draw(6, 1, 0, 0)
	c.EndPass()
	return nil
}
