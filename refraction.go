package render

import (
	"errors"

	"github.com/trogonengine/core/contracts/gfx"
)

func refractionKey() gfx.PipelineKey { return fullscreenKey(refractionShader, 0, hdrFormat) }

// Resolving also stores the multisample attachment, preserving coverage
// for any geometry drawn after the opaque snapshot.
func (t *viewTargets) resolveScene(c *gfx.CommandList) {
	for j := len(c.Passes) - 1; j >= 0; j-- {
		pass := &c.Passes[j]
		if pass.Color.Target == t.msColor {
			pass.Color.Resolve = t.hdr
			return
		}
	}
}

// Transparent surfaces do not read the opaque reflection buffer. Reuse
// that binding for the opaque snapshot to stay within the sampler limit.
func (r *Renderer) prepareTransmission(ctx *gfx.PassContext) error {
	t := r.cur
	t.transparentGroup = t.litGroup
	for _, b := range r.blended {
		if mat, ok := r.material(b.material); !ok || !mat.refractive {
			continue
		}
		pipe, ready, failed := r.ready(refractionKey())
		if failed {
			return errors.New("refraction pipeline failed")
		}
		if !ready {
			return nil
		}
		var err error
		if t.refraction == 0 {
			t.refraction, err = r.dev.CreateTexture(&gfx.TextureDesc{Label: "scene.refraction", Width: t.bw, Height: t.bh, Format: hdrFormat, Usage: gfx.TextureRenderTarget | gfx.TextureSampled, Tag: gfx.MemRenderTarget})
			if err != nil {
				return err
			}
		}
		if t.refractGroup == 0 {
			t.refractGroup, err = r.litGroup("refraction", t.ao, &t.lb, t.refraction)
			if err != nil {
				return err
			}
		}
		c := ctx.Cmds
		if ctx.Samples > 1 {
			t.resolveScene(c)
		}
		c.BeginPass(gfx.RenderPassDesc{Label: "refraction", Color: gfx.ColorAttachment{Target: t.refraction}, Width: t.w, Height: t.h})
		c.SetPipeline(pipe)
		c.SetBindGroup(0, ctx.FrameGroup)
		c.SetBindGroup(1, t.postGroup)
		c.Draw(3, 1, 0, 0)
		c.EndPass()
		t.transparentGroup = t.refractGroup
		break
	}
	return nil
}
