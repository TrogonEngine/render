package render

import "github.com/trogonengine/core/contracts/gfx"

func opticalKey() gfx.PipelineKey {
	k := fullscreenKey(opticalShader, 0, hdrFormat)
	k.Blend = gfx.BlendAlpha
	return k
}

// Explicit layers and arbitrary material shaders require their authored
// ordering. Decide before uploading the frame so every fragment agrees.
func (r *Renderer) canAccumulate(p *gfx.FramePacket) bool {
	if r.hasRefractivePanes(2) || len(p.Volumes) > 0 {
		return false
	}
	for _, b := range r.blended {
		if m, ok := r.material(b.material); !ok || (!m.builtinPBR() && m.lit.Shader != cableShader) {
			return false
		}
	}
	active := len(r.blended) > 0 || len(p.GPUEmitters) > 0
	for i := range p.Billboards {
		q := &p.Billboards[i]
		if q.Layer != 0 {
			return false
		}
		active = active || lookOf(p, q).Blend != gfx.ParticleAdditive
	}
	return active
}

func (r *Renderer) drawOptical(ctx *gfx.PassContext) error {
	t, c := r.cur, ctx.Cmds
	var err error
	if t.optical == 0 {
		t.optical, err = r.dev.CreateTexture(&gfx.TextureDesc{Label: "optical", Width: t.bw, Height: t.bh, Format: hdrFormat, Usage: gfx.TextureRenderTarget | gfx.TextureSampled, Tag: gfx.MemRenderTarget})
		if err != nil {
			return err
		}
	}
	if t.opticalGroup == 0 {
		bindings := r.postBindings(t, r.shared.white)
		bindings.Hdr = t.optical
		t.opticalGroup, err = r.dev.CreateBindGroup(&gfx.BindGroupDesc{Label: "optical", Layout: r.lay.postPass, Entries: bindings.entries()})
		if err != nil {
			return err
		}
	}
	// One single-sample accumulator even with MSAA. Test against the current
	// camera prepass. Preserve the original MSAA colour until compositing.
	t.mixed.consumedQuads = true
	c.BeginPass(gfx.RenderPassDesc{Label: "optical.accumulate", Width: t.w, Height: t.h, Color: gfx.ColorAttachment{Target: t.optical, Load: gfx.LoadClear}, HasDepth: true, Depth: gfx.DepthAttachment{Target: t.depth, Load: gfx.LoadKeep}})
	c.SetBindGroup(0, ctx.FrameGroup)
	c.SetBindGroup(1, t.transparentGroup)
	for _, b := range r.blended {
		mat, msh, ok := r.batchObjects(b)
		if !ok {
			continue
		}
		k := r.materialShape(msh, mat.lit, b)
		k.Blend = gfx.BlendAdditive
		k = r.dispersed(k, mat, b.mirrored)
		pipe, ok, failed := r.readyFor(k, b.mirrored)
		if failed {
			c.EndPass()
			return errBuiltinFailed
		}
		if !ok {
			r.stats.SkippedDraws++
			continue
		}
		c.SetPipeline(pipe)
		c.SetBindGroup(1, r.groupFor(t, mat, t.transparentGroup))
		c.SetBindGroup(2, mat.colorGroup(false))
		mode := drawDirect
		if r.resident.indirect(b) {
			mode = drawCulled
		}
		r.drawBatch(b, msh, mode)
	}
	if err := r.drawEffects(ctx, true); err != nil {
		c.EndPass()
		return err
	}
	additive := false
	for _, run := range r.quadRuns {
		if run.view != ctx.ViewIndex {
			continue
		}
		if run.key.Blend == gfx.BlendAdditive {
			additive = true
			continue
		}
		run.key.SampleCount, run.key.Blend = 0, gfx.BlendAdditive
		c.SetBindGroup(1, r.blendedGroup(t, t.transparentGroup))
		c.SetBindGroup(3, r.looks.sceneGroup(t))
		if err = r.drawQuads(ctx, &run, len(r.order)+int(run.first), run.size); err != nil {
			c.EndPass()
			return err
		}
	}
	c.EndPass()
	pipe, ready, failed := r.ready(r.sceneKey(opticalKey(), false))
	if failed {
		return errBuiltinFailed
	}
	if !ready {
		return nil
	}
	c.BeginPass(r.colorPass(ctx, "optical.composite"))
	c.SetPipeline(pipe)
	c.SetBindGroup(0, ctx.FrameGroup)
	c.SetBindGroup(1, t.opticalGroup)
	c.Draw(3, 1, 0, 0)
	c.EndPass()
	ctx.ColorLoad = gfx.LoadKeep
	if !additive {
		return nil
	}
	// Pure emission adds to the result without increasing extinction.
	c.BeginPass(r.viewPass(ctx))
	defer c.EndPass()
	c.SetBindGroup(0, ctx.FrameGroup)
	c.SetBindGroup(1, r.blendedGroup(t, t.litGroup))
	c.SetBindGroup(3, r.looks.sceneGroup(t))
	for _, run := range r.quadRuns {
		if run.view == ctx.ViewIndex && run.key.Blend == gfx.BlendAdditive {
			if err = r.drawQuads(ctx, &run, len(r.order)+int(run.first), run.size); err != nil {
				return err
			}
		}
	}
	return nil
}
