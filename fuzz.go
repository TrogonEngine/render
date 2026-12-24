package render

import (
	"fmt"

	"github.com/trogonengine/core/contracts/gfx"
)

// fuzzProgram builds the shader of fine hair when the first material asks
// for it (fuzz.wgsl). lit_vertex.wgsl widens the hairs.
func (r *Renderer) fuzzProgram(d *gfx.MaterialDesc) error {
	if d.Alpha != gfx.AlphaBlend || len(d.Features) != 0 || d.Params.GlassIOR != 0 {
		return fmt.Errorf("render: material %q: fine hair needs alpha blend, no features and no glass", d.Label)
	}
	if r.cache.has(gfx.ShaderFuzz) {
		return nil
	}
	return r.registerShapeProgram(gfx.ShaderFuzz, "#include \"fuzz.wgsl\"\n", r.lay.material, "FUZZ")
}
