package render

import (
	"fmt"
	"github.com/trogonengine/core/contracts/gfx"
)

// Upscaler is independent of scene anti-aliasing. The zero value uses
// the existing hardware-filtered resolve at reduced resolutions.
type Upscaler string

const (
	UpscaleBilinear Upscaler = "bilinear"
	UpscaleFSR1     Upscaler = "fsr1"
	easuShader               = "trogon.easu"
)

func (c *Config) validateUpscaler() error {
	switch c.Upscaler {
	case "", UpscaleBilinear:
	case UpscaleFSR1:
		switch c.ResolutionScale {
		case 0:
			c.ResolutionScale = .75
		case .5, .75:
		default:
			return fmt.Errorf("render: fsr1 requires 0.5 or 0.75 scene resolution scale")
		}
	default:
		return fmt.Errorf("render: unknown upscaler %q (bilinear or fsr1)", c.Upscaler)
	}
	return nil
}

func (r *Renderer) fsr() bool  { return r.cfg.Upscaler == UpscaleFSR1 }
func easuKey() gfx.PipelineKey { return fullscreenKey(easuShader, 0, hdrFormat) }

// Tone map once per input pixel. The existing output-size AA surface
// receives the upscaled image. RCAS runs at presentation, after history.
func (r *Renderer) encodeLow(ctx *gfx.PassContext, t *viewTargets, pipe gfx.PipelineID, group gfx.BindGroupID) error {
	e := &t.edges
	if e.low == 0 {
		id, err := r.dev.CreateTexture(&gfx.TextureDesc{Label: "fsr.input", Width: t.bw, Height: t.bh, Format: hdrFormat, Usage: gfx.TextureRenderTarget | gfx.TextureSampled, Tag: gfx.MemRenderTarget})
		if err != nil {
			return err
		}
		e.low = id
	}
	if e.upscale == 0 {
		b := r.postBindings(t, r.shared.white)
		b.Hdr = e.low
		id, err := r.dev.CreateBindGroup(&gfx.BindGroupDesc{Label: "fsr.easu", Layout: r.lay.postPass, Entries: b.entries()})
		if err != nil {
			return err
		}
		e.upscale = id
	}
	c := ctx.Cmds
	c.BeginPass(gfx.RenderPassDesc{Label: "fsr.input", Color: gfx.ColorAttachment{Target: t.gradeInto(e.low), Load: gfx.LoadClear}, Width: t.w, Height: t.h})
	c.SetPipeline(pipe)
	c.SetBindGroup(0, ctx.FrameGroup)
	c.SetBindGroup(1, group)
	t.bindSamples(c)
	c.Draw(3, 1, 0, 0)
	c.EndPass()
	return r.drawStyle(ctx, t, e.low)
}
