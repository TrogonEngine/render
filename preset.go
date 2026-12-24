package render

import (
	"fmt"

	"github.com/trogonengine/core/contracts/gfx"
)

// AntiAliasing selects one scene edge filter. The HUD is composited afterwards.
type AntiAliasing string

const (
	AAAuto   AntiAliasing = "auto"
	AAOff    AntiAliasing = "off"
	AAFXAA   AntiAliasing = "fxaa"
	AAMSAA4x AntiAliasing = "msaa4x"
	// AASpatial reconstructs edges after lens effects, atmosphere and grading.
	AASpatial AntiAliasing = "spatial"
	// AAQuality adds four-sample geometry coverage where supported.
	AAQuality AntiAliasing = "quality"
	// AATemporal accumulates subpixel samples across frames before HUD composition.
	AATemporal AntiAliasing = "taa"
	// AATemporal4x combines temporal accumulation with four-sample geometry.
	AATemporal4x AntiAliasing = "taa4x"
)

func resolveAA(mode AntiAliasing, preset string, backend gfx.Backend) (AntiAliasing, error) {
	switch mode {
	case "":
		// Presets also control lighting and specular filtering. Existing
		// packet clients use them to measure unfiltered single-sample
		// output on Low and software. Reserve post AA for explicit opt-in.
		if preset == "" || preset == "Low" || backend == gfx.BackendSoftware {
			return AAOff, nil
		}
		return AAMSAA4x, nil
	case AAAuto:
		if preset == "" || preset == "Low" || backend == gfx.BackendSoftware {
			return AAFXAA, nil
		}
		return AAMSAA4x, nil
	case AATemporal4x:
		if backend == gfx.BackendSoftware {
			return AATemporal, nil
		}
		return mode, nil
	case AAQuality:
		if backend == gfx.BackendSoftware {
			return AASpatial, nil
		}
		return mode, nil
	case AAOff, AAFXAA, AASpatial, AATemporal:
		return mode, nil
	case AAMSAA4x:
		if backend == gfx.BackendSoftware {
			return "", fmt.Errorf("render: software does not support multisampled depth, use fxaa or auto")
		}
		return mode, nil
	default:
		return "", fmt.Errorf("render: invalid anti-aliasing %q (auto, off, fxaa, msaa4x, spatial, quality, taa, taa4x)", mode)
	}
}

// AntiAliasing reports the effective mode, including automatic fallback.
func (r *Renderer) AntiAliasing() AntiAliasing { return r.aa }

// SetAntiAliasing changes the override between frames. AAAuto follows
// subsequent preset changes. Explicit overrides persist across them.
func (r *Renderer) SetAntiAliasing(mode AntiAliasing) error {
	if r.closed {
		return gfx.ErrClosed
	}
	if r.inFrame || !r.builtins {
		return fmt.Errorf("render: anti-aliasing requires built-in passes between frames")
	}
	return r.setQuality(r.stats.Preset, mode)
}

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
		if err := r.scalable(); err != nil {
			return err
		}
	}
	return r.setQuality(name, r.cfg.AntiAliasing)
}

func (r *Renderer) setQuality(name string, mode AntiAliasing) error {
	aa, err := resolveAA(mode, name, r.dev.Caps().Backend)
	if err != nil {
		return err
	}
	if r.fidelity != nil && aa != AATemporal {
		return fmt.Errorf("render: detach %s before changing temporal AA: %w", r.adapter.Name, gfx.ErrUnsupported)
	}
	r.cfg.AntiAliasing = mode
	if aa == r.aa && name == r.stats.Preset {
		return nil
	}
	wasLow := r.low()
	wasMS := r.msaa()
	wasSpatial := r.spatial()
	wasTemporal := r.temporal()
	wasPost := r.tonemapKey(r.cfg.ColorFormat)
	wasInput := r.edgeInputKey()
	r.aa, r.stats.Preset = aa, name
	if r.temporal() && !wasTemporal {
		r.cache.Request(temporalKey(), motionKey())
	}
	if wasTemporal != r.temporal() {
		r.motion.release(r)
		for i := range r.views {
			t := &r.views[i]
			t.taa.release(r)
			if h := t.volume.filter; h != nil {
				h.last = airHistory{}
			}
		}
	}
	if wasPost != r.tonemapKey(r.cfg.ColorFormat) || (r.spatial() && wasInput != r.edgeInputKey()) {
		if r.spatial() {
			r.cache.Request(r.edgeInputKey())
		}
		r.cache.Request(r.tonemapKey(r.cfg.ColorFormat))
		for i := range r.views {
			if f := r.views[i].outFormat; f != gfx.FormatUndefined {
				r.cache.Request(r.tonemapKey(f))
			}
		}
	}
	four := r.msaa()
	if four && !wasMS {
		r.cache.Request(r.msKeys()...)
		for _, m := range r.materials.All() {
			r.requestSamples(m.lit)
		}
	}
	if wasSpatial && !r.spatial() && four == wasMS {
		for i := range r.views {
			r.views[i].edges.release(r)
		}
	}
	if wasLow != r.low() || four != wasMS {
		// Both the size buckets and the first bloom level may change.
		for i := range r.views {
			r.freeTargets(&r.views[i], true)
		}
	}
	r.invalidate()
	return nil
}

// Preset returns the active quality policy without collecting device statistics.
func (r *Renderer) Preset() string { return r.stats.Preset }

func (r *Renderer) low() bool { return r.stats.Preset == "Low" }
func (r *Renderer) sceneScale() float32 {
	if r.autoScale {
		return r.presetScale()
	}
	return r.cfg.ResolutionScale
}
func (r *Renderer) presetScale() float32 {
	if r.low() {
		return .75
	}
	return 1
}
func (r *Renderer) cascades() int {
	if r.low() {
		return 1
	}
	return r.cfg.Cascades
}
func (r *Renderer) shadowSlots() int {
	if r.low() {
		return min(4, r.cfg.LocalShadowLayers)
	}
	return r.cfg.LocalShadowLayers
}
func (r *Renderer) bloomLevels(w, h uint32, dst *[maxBloomLevels][2]uint32) int {
	if r.low() {
		w, h = w/2, h/2
	}
	return bloomSizes(w, h, dst)
}

func (r *Renderer) msaa() bool {
	return r.aa == AAMSAA4x || r.aa == AAQuality || r.aa == AATemporal4x
}

func (r *Renderer) temporal() bool { return r.aa == AATemporal || r.aa == AATemporal4x }

func (r *Renderer) spatial() bool {
	return r.aa == AASpatial || r.aa == AAQuality || r.temporal() || r.fsr()
}

// PrewarmSettings makes the renderer build the pipelines every value of
// [Renderer.SetAntiAliasing] and [Renderer.SetPreset] needs, not only the
// current ones, so that a settings menu never waits for a compile. Call it
// between frames, before the scene's materials are loaded where possible.
func (r *Renderer) PrewarmSettings(outputs ...gfx.TextureFormat) {
	if r.closed || r.allSettings {
		return
	}
	r.allSettings = true
	r.cache.Request(r.BuiltinKeys(outputs...)...)
	if r.anyMSAA() {
		for _, m := range r.materials.All() {
			r.requestSamples(m.lit)
		}
	}
}

// anyMSAA reports whether a setting the player may choose needs the
// multisampled pipelines. The software driver has none.
func (r *Renderer) anyMSAA() bool {
	return r.allSettings && r.dev.Caps().Backend != gfx.BackendSoftware
}

func multisampled(k gfx.PipelineKey, write bool) gfx.PipelineKey {
	k.SampleCount = 4
	k.Depth.Write = write && k.Blend == gfx.BlendOpaque
	return k
}
func (r *Renderer) sceneKey(k gfx.PipelineKey, write bool) gfx.PipelineKey {
	k = r.lightKey(k)
	if !write && r.lightExtras.media && r.cache.hasLightExtras(k.Shader) {
		k.Lighting = 1
	}
	k.ShadingRate = write && r.rates.drawing
	if r.msaa() {
		return multisampled(k, write)
	}
	return k
}
func (r *Renderer) msKeys() []gfx.PipelineKey {
	return []gfx.PipelineKey{
		multisampled(r.defMat.lit, true), multisampled(r.skinKey(r.defMat.lit), true),
		multisampled(errorKey(false), true), multisampled(skyKey(), false), multisampled(quadKey(), false),
	}
}
func (r *Renderer) requestSamples(k gfx.PipelineKey) {
	r.cache.Request(multisampled(k, true))
	if k.Shader == LitShader {
		r.cache.Request(multisampled(r.skinKey(k), true))
		r.cache.Request(r.morphKeys(multisampled(k, true))...)
	}
	r.cache.Request(r.extraKeys(multisampled(k, true))...)
}
