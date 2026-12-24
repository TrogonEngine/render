package render

import (
	"fmt"

	"github.com/trogonengine/core/contracts/gfx"
)

const interpolateShader = "trogon.interpolate"

// InterpolateView renders the midpoint between the last two successful
// temporal frames. The returned texture contains sRGB bytes in RGBA8Unorm,
// before HUD composition. It belongs to the renderer and is valid until the
// next Render or quality change. No CPU pixel transfer or history advancement.
// A missing pair (including a camera cut) returns ok=false.
func (r *Renderer) InterpolateView(i int) (id gfx.TextureID, ok bool, err error) {
	if r.closed {
		return 0, false, gfx.ErrClosed
	}
	if r.inFrame || i < 0 || i >= len(r.views) {
		return 0, false, fmt.Errorf("render: invalid interpolation request for view %d", i)
	}
	t := &r.views[i]
	h := &t.taa
	if !r.temporal() || h.last.age == 0 || h.last.frame != r.stats.Frames {
		return 0, false, nil
	}
	if h.generatedFrame == h.last.frame {
		return h.generated, true, nil
	}
	if err := r.throttle(); err != nil {
		return 0, false, err
	}
	var pipe gfx.PipelineID
	if r.adapter.Generate == nil {
		key := fullscreenKey(interpolateShader, 0, gfx.FormatRGBA8Unorm)
		pipe, err = r.cache.Get(key)
		if err != nil {
			return 0, false, err
		}
	}
	if h.generated == 0 {
		h.generated, err = r.dev.CreateTexture(&gfx.TextureDesc{Label: "interpolated", Width: t.nativeBW, Height: t.nativeBH, Format: gfx.FormatRGBA8Unorm, Usage: gfx.TextureRenderTarget | gfx.TextureSampled | gfx.TextureCopySrc, Tag: gfx.MemRenderTarget})
		if err != nil {
			return 0, false, err
		}
	}
	// finish already rotated the history. The next write slot contains the older image.
	latest := &h.frames[1-h.write]
	if latest.pair == 0 {
		velocity := h.velocity
		if velocity == 0 {
			velocity = r.shared.white
		}
		b := temporalPassBindings{TaaMotion: velocity, TaaScene: latest.color, TaaDepth: t.depth, TaaPrevious: h.frames[h.write].color}
		latest.pair, err = r.dev.CreateBindGroup(&gfx.BindGroupDesc{Label: "interpolation.pair", Layout: r.lay.temporalPass, Entries: b.entries()})
		if err != nil {
			return 0, false, err
		}
	}
	c := &r.cmds
	c.Reset()
	if r.adapter.Generate != nil {
		d := h.adapterFrame
		d.Scene, d.Previous, d.Output, d.OutputFormat, d.InputGroup = latest.color, h.frames[h.write].color, h.generated, gfx.FormatRGBA8Unorm, latest.pair
		if err := encodeAdapter(c, r.adapter.Generate, d); err != nil {
			return 0, false, err
		}
	} else {
		c.BeginPass(gfx.RenderPassDesc{Label: "interpolate", Color: gfx.ColorAttachment{Target: h.generated, Load: gfx.LoadClear}, Width: t.nativeW, Height: t.nativeH})
		c.SetPipeline(pipe)
		c.SetBindGroup(0, t.frameGroup)
		c.SetBindGroup(groupTemporalPass, latest.pair)
		c.Draw(3, 1, 0, 0)
		c.EndPass()
	}
	idx, err := r.dev.Submit(c)
	if err != nil {
		return 0, false, err
	}
	r.last = idx
	r.deletion.seal(idx)
	r.inflight = append(r.inflight, idx)
	h.generatedFrame = h.last.frame
	return h.generated, true, nil
}
