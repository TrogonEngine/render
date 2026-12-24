package render

import "github.com/trogonengine/core/contracts/gfx"

// Allocate on first use, and keep each view's target until its size
// bucket is retired. Live weather changes require no texture churn.
type volumeTargets struct {
	filter    *airFilter
	air       gfx.TextureID
	post, hud gfx.BindGroupID
	pipe      gfx.PipelineID
}

func volumeKey() gfx.PipelineKey { return fullscreenKey(volumeShader, 0, hdrFormat) }

func (v *volumeTargets) release(r *Renderer) {
	if v.filter != nil {
		v.filter.release(r)
	}
	r.Defer(v.hud.Resource())
	r.Defer(v.post.Resource())
	r.Defer(v.air.Resource())
	*v = volumeTargets{}
}

func (r *Renderer) prepareVolume(t *viewTargets, env *gfx.Environment) error {
	v := &t.volume
	v.pipe = 0
	if !r.builtins || !env.HalfResolutionAtmosphere || (env.Fog.Density <= 0 && (env.Clouds.Density <= 0 || env.Clouds.Thickness <= 0 || env.Clouds.Coverage <= 0)) {
		return nil
	}
	pipe, ok, failed := r.ready(r.fogLightKey(volumeKey()))
	if failed {
		return errBuiltinFailed
	}
	if !ok {
		return nil
	} // integrate inline until the pipeline is ready
	if v.air == 0 {
		id, err := r.dev.CreateTexture(&gfx.TextureDesc{Label: "atmosphere", Width: (t.bw + 1) / 2, Height: (t.bh + 1) / 2, Format: hdrFormat, Usage: gfx.TextureRenderTarget | gfx.TextureSampled, Tag: gfx.MemRenderTarget})
		if err != nil {
			return err
		}
		v.air = id
	}
	if r.cfg.TemporalAtmosphere {
		if v.filter == nil {
			v.filter = new(airFilter)
		}
		if err := v.filter.prepare(r, t); err != nil {
			return err
		}
	}
	group, prompt := &v.post, r.shared.white
	if t.surface && r.hud.scale > 0 {
		group, prompt = &v.hud, r.hud.texture
	}
	air := v.air
	if h := v.filter; h != nil && h.pipe != 0 {
		dst := &h.frames[h.write]
		air, group = dst.color, &dst.post
		if t.surface && r.hud.scale > 0 {
			group = &dst.hud
		}
	}
	if *group == 0 {
		b := r.postBindings(t, prompt)
		b.AirBuffer = air
		id, err := r.dev.CreateBindGroup(&gfx.BindGroupDesc{Label: "atmosphere.resolve", Layout: r.lay.postPass, Entries: b.entries()})
		if err != nil {
			return err
		}
		*group = id
	}
	v.pipe = pipe
	return nil
}
