package render

import (
	"github.com/go-gl/mathgl/mgl32"
	"github.com/trogonengine/core/contracts/gfx"
)

// The two native-resolution surfaces alternate after successful submissions.
// Each holds display-linear colour and the square root of reverse-Z in alpha.
type temporalFrame struct {
	sources                 temporalPassBindings
	color                   gfx.TextureID
	input, plain, hud, pair gfx.BindGroupID
}

type temporalCamera struct {
	lensHistory
	jitter       mgl32.Vec2
	age          uint64
	raySize      mgl32.Vec4
	wind, phase  mgl32.Vec4
	paths, flows [4]mgl32.Vec4
}

type temporalTargets struct {
	layers         temporalLayers
	adapterFrame   TemporalDispatch
	generated      gfx.TextureID
	generatedFrame uint64
	velocity       gfx.TextureID
	base, sums     gfx.TextureID
	merge          gfx.BindGroupID
	blur           [2]motionLens
	frames         [2]temporalFrame
	last, next     temporalCamera
	write          int
	encoded        bool
}

func temporalKey() gfx.PipelineKey { return fullscreenKey(temporalShader, 0, hdrFormat) }

func (h *temporalTargets) release(r *Renderer) {
	for _, b := range h.blur {
		r.Defer(b.group.Resource())
	}
	for _, s := range h.frames {
		r.Defer(s.input.Resource())
		r.Defer(s.pair.Resource())
		r.Defer(s.plain.Resource())
		r.Defer(s.hud.Resource())
	}
	h.layers.release(r)
	for _, s := range h.frames {
		r.Defer(s.color.Resource())
	}
	r.Defer(h.merge.Resource())
	r.Defer(h.base.Resource())
	r.Defer(h.sums.Resource())
	r.Defer(h.velocity.Resource())
	r.Defer(h.generated.Resource())
	*h = temporalTargets{}
}

func (h *temporalTargets) finish(frame uint64, complete bool) {
	if complete && h.encoded && h.next.frame == frame {
		h.layers.last = h.layers.count
		for i := range h.layers.count {
			h.layers.panes[i].previous = h.layers.panes[i].owner
		}
		h.last = h.next
		h.write = 1 - h.write
	} else {
		h.layers.last = 0
		h.last = temporalCamera{}
	}
	h.encoded = false
}

// Eight centred, zero-mean subpixel offsets in output pixels. Stratifying
// both axes keeps the cycle balanced even on horizontal or vertical edges.
func temporalOffsets() [8]mgl32.Vec2 {
	return [8]mgl32.Vec2{
		{1, -3}, {-1, 3}, {5, 1}, {-3, -5}, {-5, 5}, {-7, -1}, {3, 7}, {7, -7},
	}
}

func (h *temporalTargets) fill(f *gpuFrame, v *gfx.View, frame uint64, multisampled bool) {
	c := h.last
	h.next = temporalCamera{wind: f.Wind, phase: f.WindPhase, paths: f.WindPaths, flows: f.WindFlows, lensHistory: lensHistory{frame, v.View, v.Proj, v.Lens.Origin, f.OutputSize, v.Target}}
	// Use a centred, spatially filtered first frame. Projection changes,
	// discontinuities and missing views start a new sequence.
	if c.frame == 0 || c.frame+1 != frame || v.Lens.Cut || c.target != v.Target || c.size != f.OutputSize || c.proj != v.Proj {
		return
	}
	// Motion maps between stable cameras. A fixed camera needs no inverse
	// and stays exactly still even at large local coordinates.
	f.TemporalClip = mgl32.Ident4()
	if o := v.Lens.Origin; o != c.origin || c.view != v.View {
		shift := mgl32.Translate3D(float32(o[0]-c.origin[0]), float32(o[1]-c.origin[1]), float32(o[2]-c.origin[2]))
		relative := c.view.Mul4(shift).Mul4(v.View.Inv())
		// Trace is 1+2*cos(angle) for a rigid rotation, including roll.
		if relative.Col(3).Vec3().LenSqr() > 64 || relative[0]+relative[5]+relative[10] < 2.7 {
			return
		}
		f.TemporalClip = c.proj.Mul4(relative).Mul4(f.InvProj)
	}
	f.PriorWind, f.PriorWindPhase = c.wind, c.phase
	f.PriorWindPaths, f.PriorWindFlows = c.paths, c.flows
	f.TemporalWeight = min(.9, float32(c.age+1)/float32(c.age+2))
	offsets := temporalOffsets()
	offset := offsets[c.age%uint64(len(offsets))]
	// Cover one complete input pixel even at half resolution.
	grid := f.OutputSize
	if f.TemporalUpscale != 0 {
		grid = f.Viewport
	}
	j := mgl32.Vec2{offset[0] * grid[2] / 8, -offset[1] * grid[3] / 8}
	// Four coverage samples already span the pixel. Jitter within a
	// quarter-pixel stratum to keep fine geometry from oscillating across
	// neighbouring pixels. Upscaling still needs the full input footprint.
	if multisampled && f.TemporalUpscale == 0 {
		j = j.Mul(.25)
	}
	h.next.jitter, h.next.age = j, c.age+1
	f.TemporalJitter = mgl32.Vec4{j[0], j[1], c.jitter[0], c.jitter[1]}
	// Apply only to the raster camera. Culling, shadow fits and lens motion
	// use the stable projection. The inverse must match for depth effects.
	raster := mgl32.Translate3D(j[0], j[1], 0)
	undo := mgl32.Translate3D(-j[0], -j[1], 0)
	f.Proj = raster.Mul4(f.Proj)
	f.ViewProj = raster.Mul4(f.ViewProj)
	f.InvProj = f.InvProj.Mul4(undo)
	f.InvViewProj = f.InvViewProj.Mul4(undo)
}

func (r *Renderer) resolveTemporal(ctx *gfx.PassContext, t *viewTargets, group *gfx.BindGroupID) (bool, error) {
	pipe, ok, failed := r.ready(temporalKey())
	if failed {
		return false, errBuiltinFailed
	}
	if !ok {
		return false, nil
	}
	h := &t.taa
	for i := range h.frames {
		s := &h.frames[i]
		if s.color != 0 {
			continue
		}
		id, err := r.dev.CreateTexture(&gfx.TextureDesc{Label: "taa.history", Width: t.nativeBW, Height: t.nativeBH, Format: hdrFormat, Usage: gfx.TextureSampled | gfx.TextureRenderTarget, Tag: gfx.MemRenderTarget})
		if err != nil {
			return false, err
		}
		s.color = id
	}
	dst := &h.frames[h.write]
	target := dst.color
	b := temporalPassBindings{TaaMotion: h.velocity, TaaScene: t.edges.color, TaaDepth: t.depth, TaaPrevious: h.frames[1-h.write].color}
	if b.TaaMotion == 0 {
		b.TaaMotion = r.shared.white
	}
	if r.fidelity != nil {
		b.TaaScene = r.fidelity.views[ctx.ViewIndex].images[0]
	}
	// Removing the last pane exposes the previous opaque history immediately.
	if h.layers.last != 0 {
		b.TaaPrevious = h.layers.opaque[1-h.write]
	}
	if h.layers.count != 0 {
		if ok, err := r.resolveTransparentLayers(ctx, t); !ok {
			return false, err
		}
		b.TaaScene, b.TaaMotion, target = dst.color, h.layers.solid, h.layers.opaque[h.write]
	}
	if dst.input == 0 || dst.sources != b {
		id, err := r.dev.CreateBindGroup(&gfx.BindGroupDesc{Label: "taa.input", Layout: r.lay.temporalPass, Entries: b.entries()})
		if err != nil {
			return false, err
		}
		r.Defer(dst.input.Resource())
		dst.input, dst.sources = id, b
	}
	// On a cut, seed history but present the normal spatial AA result.
	if r.frame.TemporalWeight > 0 || r.adapter.Upscale != nil {
		g, prompt := &dst.plain, r.shared.white
		if t.surface && r.hud.scale > 0 {
			g, prompt = &dst.hud, r.hud.texture
		}
		if *g == 0 {
			b := r.postBindings(t, prompt)
			b.Hdr = dst.color
			id, err := r.dev.CreateBindGroup(&gfx.BindGroupDesc{Label: "taa.present", Layout: r.lay.postPass, Entries: b.entries()})
			if err != nil {
				return false, err
			}
			*g = id
		}
		*group = *g
	}
	c := ctx.Cmds
	if r.adapter.Generate != nil || r.adapter.Upscale != nil {
		h.adapterFrame = r.adapterFrame(ctx, t, dst)
		if r.adapter.Upscale != nil {
			if err := encodeAdapter(c, r.adapter.Upscale, h.adapterFrame); err != nil {
				return false, err
			}
			h.encoded = true
			return true, nil
		}
	}
	c.BeginPass(gfx.RenderPassDesc{Label: "aa.temporal", Color: gfx.ColorAttachment{Target: target}, Width: ctx.Width, Height: ctx.Height})
	c.SetPipeline(pipe)
	c.SetBindGroup(0, ctx.FrameGroup)
	c.SetBindGroup(groupTemporalPass, dst.input)
	c.Draw(3, 1, 0, 0)
	c.EndPass()
	if h.layers.count != 0 {
		if ok, err := r.combineLayers(ctx, t, layerCompose); !ok {
			return false, err
		}
	}
	h.encoded = true
	return true, nil
}
