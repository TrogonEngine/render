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

// Glass needs transmitted colour and thin cables need the radiance
// behind their edges. Both can share the opaque snapshot and binding.
func (r *Renderer) prepareTransmission(ctx *gfx.PassContext) error {
	t := r.cur
	t.transparentGroup = t.litGroup
	for _, b := range r.blended {
		mat, ok := r.material(b.material)
		if !ok || !mat.refractive && mat.lit.Shader != cableShader {
			continue
		}
		// A wire behind the camera can still cast or appear in the ocean
		// mirror. Only a direct view of it needs the backlight snapshot.
		if mat.lit.Shader == cableShader && !r.batchInView(b, t) {
			continue
		}
		ready, err := r.snapshotScene(ctx)
		if err != nil {
			return err
		}
		if ready {
			t.transparentGroup = t.refractGroup
		}
		break
	}
	return nil
}

// snapshotScene copies the colour and depth drawn so far into t.refraction.
// It reports false while its pipeline is being built.
func (r *Renderer) snapshotScene(ctx *gfx.PassContext) (bool, error) {
	t := r.cur
	pipe, ready, failed := r.ready(refractionKey())
	if failed {
		return false, errors.New("refraction pipeline failed")
	}
	if !ready {
		return false, nil
	}
	var err error
	if t.refraction == 0 {
		t.refraction, err = r.dev.CreateTexture(&gfx.TextureDesc{Label: "scene.refraction", Width: t.bw, Height: t.bh, Format: hdrFormat, Usage: gfx.TextureRenderTarget | gfx.TextureSampled, Tag: gfx.MemRenderTarget})
		if err != nil {
			return false, err
		}
	}
	if t.refractGroup == 0 {
		t.refractGroup, err = r.litGroup("refraction", t.ao, &t.lb, t.refraction)
		if err != nil {
			return false, err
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
	return true, nil
}

// Reuse a single snapshot, refreshed between sorted panes. Bound bandwidth
// for scenes with many windows. Additional panes share the last snapshot.
const maxTransmissionLayers = 8

func (r *Renderer) hasRefractivePanes(minimum uint32) bool {
	var count uint32
	for _, b := range r.blended {
		if m, ok := r.material(b.material); ok && m.refractive {
			count += b.count
			if count >= minimum {
				return true
			}
		}
	}
	return false
}
