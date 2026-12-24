package render

import "github.com/trogonengine/core/contracts/gfx"

// dispersed is the pipeline of a transparent batch. Glass with an Abbe
// number splits light while the packet asks for it, once that variant is
// built. Until then it shows its fixed index.
func (r *Renderer) dispersed(key gfx.PipelineKey, m *material, mirrored bool) gfx.PipelineKey {
	if !r.dispersion || !m.disperses {
		return key
	}
	split := key
	split.Features |= litDispersion
	want := split
	if mirrored {
		want = mirrorKey(want)
	}
	if _, ok, _ := r.optional(want); ok {
		return split
	}
	return key
}

// glassSpread is how far the index of refraction differs between the F and C
// lines.
func glassSpread(p gfx.MaterialParams) float32 {
	if v := p.Optics.AbbeNumber; v > 0 {
		return (p.GlassIOR - 1) / max(v, 1e-6)
	}
	return 0
}
