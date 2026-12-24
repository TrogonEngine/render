package render

import (
	"fmt"
	"strings"

	"github.com/go-gl/mathgl/mgl32"

	"github.com/trogonengine/core/contracts/gfx"
)

const (
	shadingRateShader = "god3.shading_rate"

	// Right before the opaque pass, with the depth of the prepass there.
	passShadingRate gfx.PassOrder = 199

	// DefaultAdaptiveShading is a value of [Config.AdaptiveShading] whose
	// picture is hard to tell from the full one. The paper takes larger ones,
	// with which blocks show in soft highlights.
	DefaultAdaptiveShading = 0.01

	// rateRefresh is how many frames it takes until each tile was shaded in
	// full once. See shading_rate.wgsl.
	rateRefresh = 8
)

func shadingRateKey() gfx.PipelineKey { return fullscreenKey(shadingRateShader, 0, gfx.FormatR8Uint) }

// rateState belongs to the renderer.
type rateState struct {
	mark    rateMark
	missing bool                  // a pipeline for passes with rates is still being built
	dev     gfx.ShadingRateDevice // nil without gfx.FeatureVariableRateShading
	drawing bool                  // the pass that is open has a rate texture
}

// rateTargets are the rates of a view.
type rateTargets struct {
	texture gfx.TextureID
	on      bool // this frame uses it
	kept    gfx.BufferID
	uniform gfx.BufferID
	group   gfx.BindGroupID
	made    shadingRatePassBindings // what group holds
	history lensHistory
	valid   bool // the last frame is there to look at
}

func (r *Renderer) startRates() error {
	if !r.dev.Caps().Features.Has(gfx.FeatureVariableRateShading) {
		return checkAdaptiveShading(r.cfg.AdaptiveShading)
	}
	r.rates.dev, _ = r.dev.(gfx.ShadingRateDevice)
	return checkAdaptiveShading(r.cfg.AdaptiveShading)
}

func checkAdaptiveShading(threshold float32) error {
	if !(threshold >= 0 && threshold <= 1) {
		return fmt.Errorf("render: adaptive shading of %v, want 0 to 1", threshold)
	}
	return nil
}

// SetAdaptiveShading changes [Config.AdaptiveShading] between frames.
func (r *Renderer) SetAdaptiveShading(threshold float32) error {
	if r.closed {
		return gfx.ErrClosed
	}
	if r.inFrame {
		return fmt.Errorf("render: adaptive shading changes between frames")
	}
	if err := checkAdaptiveShading(threshold); err != nil {
		return err
	}
	was := r.ratesWanted()
	r.cfg.AdaptiveShading = threshold
	if r.ratesWanted() && !was {
		r.cache.Request(shadingRateKey())
		for _, m := range r.materials.All() {
			r.requestRates(m)
		}
	}
	r.invalidate()
	return nil
}

// ratesWanted reports whether the opaque scene is drawn with a rate per tile.
func (r *Renderer) ratesWanted() bool {
	return r.rates.dev != nil && r.builtins && r.cfg.AdaptiveShading > 0
}

// requestRates builds the pipelines that draw m in passes with rates.
func (r *Renderer) requestRates(m *material) {
	if m.blend {
		return
	}
	keys := []gfx.PipelineKey{r.sceneKey(m.lit, true)}
	if m.table != 0 {
		keys = append(keys, tableKey(keys[0]))
	}
	for i := range keys {
		keys[i].ShadingRate = true
	}
	r.cache.Request(keys...)
}

// prepareRates readies the rates of a view for the frame.
func (r *Renderer) prepareRates(v *gfx.View, t *viewTargets) error {
	s := &t.rates
	s.valid, s.on = false, false
	// A portal's scene can be small and is seen through the main view's.
	// Traced light brings its own noise to every pixel.
	if !r.ratesWanted() || t.role == roleScene || t.path.mode != gfx.TracedLightOff {
		s.history = lensHistory{}
		return nil
	}
	tileW, tileH := r.rates.dev.ShadingRateTile()
	if tileW == 0 || tileH == 0 {
		return nil
	}
	var err error
	w, h := (t.bw+tileW-1)/tileW, (t.bh+tileH-1)/tileH
	if s.texture == 0 {
		if s.texture, err = r.dev.CreateTexture(&gfx.TextureDesc{Label: "shading-rates", Width: w, Height: h,
			Format: gfx.FormatR8Uint, Usage: gfx.TextureRenderTarget | gfx.TextureShadingRate | gfx.TextureCopySrc, Tag: gfx.MemRenderTarget}); err != nil {
			return err
		}
	}
	if s.kept == 0 {
		if s.kept, err = r.dev.CreateBuffer(&gfx.BufferDesc{Label: "shading-rates", Size: uint64(w) * uint64(h) * 8,
			Usage: gfx.BufferStorage, Tag: gfx.MemRenderTarget}); err != nil {
			return err
		}
	}
	if s.uniform == 0 {
		if s.uniform, err = r.dev.CreateBuffer(&gfx.BufferDesc{Label: "shading-rates", Size: gpuShadingRatesSize,
			Usage: gfx.BufferUniform | gfx.BufferCopyDst, Tag: gfx.MemUniform}); err != nil {
			return err
		}
	}
	b := shadingRatePassBindings{RateDepth: t.depth, RateScene: t.hdr, RateExposure: r.shared.white, Rates: s.uniform, RateKept: s.kept}
	f := &r.frame
	u := gpuShadingRates{ToLast: mgl32.Ident4(), Info: mgl32.Vec4{r.cfg.AdaptiveShading, 0, f.Env[1]}, Tile: [4]uint32{tileW, tileH, uint32(r.stats.Frames % rateRefresh), uint32(r.stats.Frames % 2)}}
	if f.Lens[3] > 0 && t.lens.exposure != 0 {
		b.RateExposure, u.Info[1] = t.lens.exposure, 1
	}
	if s.group == 0 || s.made != b {
		r.Defer(s.group.Resource())
		if s.group, err = r.dev.CreateBindGroup(&gfx.BindGroupDesc{Label: "shading-rates", Layout: r.lay.shadingRatePass, Entries: b.entries()}); err != nil {
			return err
		}
		s.made = b
	}
	last, frame := &s.history, r.stats.Frames+1
	size := mgl32.Vec4{float32(t.w), float32(t.h)}
	s.valid = !v.Lens.Cut && !r.lastIncomp && last.frame != 0 && last.frame+1 == frame && last.size == size && last.target == v.Target
	if s.valid && (last.view != v.View || last.proj != v.Proj || last.origin != v.Lens.Origin) {
		o := v.Lens.Origin
		d := mgl32.Translate3D(float32(o[0]-last.origin[0]), float32(o[1]-last.origin[1]), float32(o[2]-last.origin[2]))
		u.ToLast = last.proj.Mul4(last.view).Mul4(d).Mul4(v.View.Inv()).Mul4(f.InvProj)
	}
	*last = lensHistory{frame, v.View, v.Proj, v.Lens.Origin, size, v.Target}
	s.on = true
	var data [gpuShadingRatesSize]byte
	u.Encode(data[:])
	return r.dev.WriteBuffer(s.uniform, 0, data[:])
}

func (s *rateTargets) free(r *Renderer) {
	for _, id := range []gfx.Resource{s.texture.Resource(), s.kept.Resource(), s.uniform.Resource(), s.group.Resource()} {
		r.Defer(id)
	}
	*s = rateTargets{}
}

// shadingRatePass fills the rates of the view.
type shadingRatePass struct{ r *Renderer }

func (shadingRatePass) Name() string     { return "shading-rate" }
func (shadingRatePass) OwnTargets() bool { return true }

func (p shadingRatePass) Encode(ctx *gfx.PassContext) error {
	r, s := p.r, &p.r.cur.rates
	if !s.on {
		return nil
	}
	pipe, ok, failed := r.optional(shadingRateKey())
	if failed {
		return fmt.Errorf("render: %w", errBuiltinFailed)
	}
	c, t := ctx.Cmds, r.cur
	tileW, tileH := r.rates.dev.ShadingRateTile()
	// Cleared, it holds the full rate.
	c.BeginPass(gfx.RenderPassDesc{Label: "shading-rates", Color: gfx.ColorAttachment{Target: s.texture}, Width: (t.w + tileW - 1) / tileW, Height: (t.h + tileH - 1) / tileH})
	if ok && s.valid {
		c.SetPipeline(pipe)
		c.SetBindGroup(0, ctx.FrameGroup)
		c.SetBindGroup(1, s.group)
		c.Draw(3, 1, 0, 0)
	}
	c.EndPass()
	return nil
}

// passFor is the render pass that the runner opens for a pass without targets
// of its own. Only the built-in opaque pass gets the rates: its pipelines are
// made for them.
func (r *Renderer) passFor(ctx *gfx.PassContext, p gfx.Pass) gfx.RenderPassDesc {
	desc := r.viewPass(ctx)
	if s := &r.cur.rates; s.on {
		if _, ok := p.(opaquePass); ok {
			desc.ShadingRate, r.rates.drawing, r.rates.missing = s.texture, true, false
			r.rates.mark = rateMark{len(r.cmds.Cmds), len(r.cmds.Passes), r.stats, r.table.stats}
		}
	}
	return desc
}

// rateMark is the state before the opaque pass.
type rateMark struct {
	commands, passes int
	stats            gfx.RenderStats
	table            MaterialTableStats
}

// endRated ends the drawing of a pass with rates. If a pipeline for it was not
// there, objects would be missing in the frame: then the pass is recorded once
// more without rates, whose pipelines the renderer had before.
func (r *Renderer) endRated(ctx *gfx.PassContext, p gfx.Pass, err error) error {
	s := &r.rates
	s.drawing = false
	if !s.missing || err != nil {
		return err
	}
	r.cmds.Cmds, r.cmds.Passes = r.cmds.Cmds[:s.mark.commands], r.cmds.Passes[:s.mark.passes]
	r.stats, r.table.stats = s.mark.stats, s.mark.table
	r.cmds.BeginPass(r.viewPass(ctx))
	return p.Encode(ctx)
}

// rated is [Renderer.optional] for a pipeline of a pass with rates.
func (r *Renderer) rated(key gfx.PipelineKey) (id gfx.PipelineID, ok, failed bool) {
	id, ok, failed = r.optional(key)
	r.rates.missing = r.rates.missing || !ok
	return id, ok, failed
}

// setRate sets the shading rate of the batch b of the opaque pass.
func (r *Renderer) setRate(c *gfx.CommandList, b *batch, m *material) {
	if r.rates.dev == nil {
		return
	}
	rate := m.rate
	if r.rates.drawing && (m.cuts || b.fading) {
		rate |= gfx.ShadingRateFixed
	}
	c.SetShadingRate(rate)
}

// cutsPixels reports whether the material's fragment shader discards.
func (r *Renderer) cutsPixels(m *material, surface bool) bool {
	if m.mask {
		return true
	}
	if m.builtinPBR() || surface {
		return false
	}
	r.cache.mu.Lock()
	defer r.cache.mu.Unlock()
	p := r.cache.programs[m.lit.Shader]
	return p == nil || strings.Contains(p.src.WGSL, "discard")
}

// ShadingRates counts the tiles of view i by the rate that the last frame drew
// them with. It waits for the GPU, so it is for tools. It is nil for a view
// without [Config.AdaptiveShading].
func (r *Renderer) ShadingRates(i int) (map[gfx.ShadingRate]int, error) {
	if i < 0 || i >= len(r.views) || !r.views[i].rates.on {
		return nil, nil
	}
	t := &r.views[i]
	dev, ok := r.dev.(interface {
		ReadTextureRegion(id gfx.TextureID, w, h uint32, dst []byte) error
	})
	if !ok {
		return nil, gfx.ErrUnsupported
	}
	tileW, tileH := r.rates.dev.ShadingRateTile()
	w, h := (t.w+tileW-1)/tileW, (t.h+tileH-1)/tileH
	texels := make([]byte, w*h)
	if err := dev.ReadTextureRegion(t.rates.texture, w, h, texels); err != nil {
		return nil, err
	}
	n := map[gfx.ShadingRate]int{}
	for _, x := range texels {
		n[gfx.ShadingRate(x)]++
	}
	return n, nil
}
