package render

import (
	"fmt"

	"github.com/trogonengine/core/contracts/gfx"
)

// SetPreset applies the game's quality policy between frames. Keep the
// shadow atlas allocated at full capacity so changing presets never
// invalidates live material bindings. Limit the layers actually drawn.
func (r *Renderer) SetPreset(name string) error {
	if r.closed {
		return gfx.ErrClosed
	}
	if r.inFrame || !r.builtins {
		return fmt.Errorf("render: preset requires built-in passes between frames")
	}
	switch name {
	case "Default", "High", "Low":
	default:
		return fmt.Errorf("render: invalid preset %q", name)
	}
	if name == r.stats.Preset {
		return nil
	}
	if name == "Low" && r.autoScale {
		for _, e := range r.passes.entries {
			if e.order >= gfx.PassPost && !e.own {
				return fmt.Errorf("render: native post passes cannot attach scaled scene depth")
			}
		}
	}
	// wgpu's software interpreter rejects multisampled depth. Vulkan
	// CPU adapters such as lavapipe still support a real four-sample pass.
	four := name != "Low" && r.dev.Caps().Backend != gfx.BackendSoftware
	if four && !r.msaa() {
		r.cache.Request(r.msKeys()...)
		for _, m := range r.materials.All() {
			r.requestSamples(m.lit)
		}
	}
	if (name == "Low") != r.low() || four != r.msaa() {
		// Both the size buckets and the first bloom level may change.
		for i := range r.views {
			r.freeTargets(&r.views[i], true)
		}
	}
	r.ctx.Packet = nil
	r.drawn = false
	r.fourSamples = four
	r.stats.Preset = name
	return nil
}

// Preset returns the active quality policy without collecting device statistics.
func (r *Renderer) Preset() string { return r.stats.Preset }

func (r *Renderer) low() bool { return r.stats.Preset == "Low" }
func (r *Renderer) sceneScale() float32 {
	if r.low() && r.autoScale {
		return .75
	}
	return r.cfg.ResolutionScale
}
func (r *Renderer) cascades() int {
	if r.low() {
		return 1
	}
	return r.cfg.Cascades
}
func (r *Renderer) shadowSlots() int {
	if r.low() {
		return 4
	}
	return MaxShadowSlots
}
func (r *Renderer) bloomLevels(w, h uint32, dst *[maxBloomLevels][2]uint32) int {
	if r.low() {
		w, h = w/2, h/2
	}
	return bloomSizes(w, h, dst)
}

// The packet-only renderer retains its single-sample contract. The game
// opts into MSAA by selecting either full-quality preset.
func (r *Renderer) msaa() bool {
	return r.fourSamples
}

func multisampled(k gfx.PipelineKey, write bool) gfx.PipelineKey {
	k.SampleCount = 4
	k.Depth.Write = write
	return k
}
func (r *Renderer) sceneKey(k gfx.PipelineKey, write bool) gfx.PipelineKey {
	if r.msaa() {
		return multisampled(k, write)
	}
	return k
}
func (r *Renderer) msKeys() []gfx.PipelineKey {
	return []gfx.PipelineKey{
		multisampled(r.defMat.lit, true), multisampled(skinKey(r.defMat.lit), true),
		multisampled(errorKey(false), true), multisampled(skyKey(), false), multisampled(quadKey(), false),
	}
}
func (r *Renderer) requestSamples(k gfx.PipelineKey) {
	r.cache.Request(multisampled(k, true))
	if k.Shader == LitShader {
		r.cache.Request(multisampled(skinKey(k), true))
	}
}
