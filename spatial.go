package render

import "github.com/trogonengine/core/contracts/gfx"

// Spatial AA needs the finished scene on both sides of an edge. The
// intermediate holds display-linear colour and perceptual luma, before HUD.
type edgeTargets struct {
	low        gfx.TextureID
	upscale    gfx.BindGroupID
	color      gfx.TextureID
	plain, hud gfx.BindGroupID
}

func (e *edgeTargets) release(r *Renderer) {
	r.Defer(e.upscale.Resource())
	r.Defer(e.low.Resource())
	r.Defer(e.hud.Resource())
	r.Defer(e.plain.Resource())
	r.Defer(e.color.Resource())
	*e = edgeTargets{}
}

func (r *Renderer) edgeInputKey() gfx.PipelineKey {
	if r.fsr() || r.fidelity != nil {
		f := uint32(4 | 32) // EDGE_INPUT and FSR_INPUT
		if r.aa == AAFXAA {
			f |= 2
		}
		return r.scenePostKey(f, hdrFormat)
	}
	f := uint32(4) // EDGE_INPUT
	if r.aa == AAFXAA {
		f |= 2 // before a style (camera_style.go)
	}
	return r.scenePostKey(f, hdrFormat)
}

func (r *Renderer) edgeGroup(t *viewTargets) (gfx.BindGroupID, error) {
	e := &t.edges
	if e.color == 0 {
		id, err := r.dev.CreateTexture(&gfx.TextureDesc{Label: "aa.scene", Width: t.nativeBW, Height: t.nativeBH, Format: hdrFormat, Usage: gfx.TextureRenderTarget | gfx.TextureSampled, Tag: gfx.MemRenderTarget})
		if err != nil {
			return 0, err
		}
		e.color = id
	}
	group, prompt := &e.plain, r.shared.white
	if t.surface && r.hud.scale > 0 {
		group, prompt = &e.hud, r.hud.texture
	}
	if *group == 0 {
		b := r.postBindings(t, prompt)
		b.Hdr = e.color
		id, err := r.dev.CreateBindGroup(&gfx.BindGroupDesc{Label: "aa.resolve", Layout: r.lay.postPass, Entries: b.entries()})
		if err != nil {
			return 0, err
		}
		*group = id
	}
	return *group, nil
}
