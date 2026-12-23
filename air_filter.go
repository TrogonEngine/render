package render

import (
	"math"

	"github.com/go-gl/mathgl/mgl32"
	"github.com/trogonengine/core/contracts/gfx"
)

// Air history belongs to a view slot. Only the volume is accumulated.
// Scene colour and moving objects are composited afterwards.
type airHistory struct {
	lamps                                 [MaxVolumetricLights]gpuLight
	camera                                lensHistory
	fog, light, shafts, clouds, sun, haze mgl32.Vec4
	layer, direction                      mgl32.Vec4
	phase                                 float32
}

type airFrame struct {
	color, depth     gfx.TextureID
	input, post, hud gfx.BindGroupID
	lens, lensHUD    gfx.BindGroupID
	exposure         gfx.TextureID
}

type airFilter struct {
	frames     [2]airFrame
	write      int
	pipe       gfx.PipelineID
	last, next airHistory
	encoded    bool
}

func airFilterKey() gfx.PipelineKey {
	k := fullscreenKey(airFilterShader, 0, hdrFormat)
	k.Depth = gfx.DepthState{Format: gfx.DepthFormatDefault, Compare: gfx.CompareAlways, Write: true}
	return k
}

func (h *airFilter) release(r *Renderer) {
	for _, s := range h.frames {
		r.Defer(s.input.Resource())
		r.Defer(s.lens.Resource())
		r.Defer(s.lensHUD.Resource())
		r.Defer(s.post.Resource())
		r.Defer(s.hud.Resource())
	}
	for _, s := range h.frames {
		r.Defer(s.depth.Resource())
		r.Defer(s.color.Resource())
	}
}

func (h *airFilter) prepare(r *Renderer, t *viewTargets) error {
	h.pipe = 0
	pipe, ok, failed := r.ready(airFilterKey())
	if failed {
		return errBuiltinFailed
	}
	if !ok {
		return nil
	}
	for i := range h.frames {
		s := &h.frames[i]
		if s.depth != 0 {
			continue
		}
		desc := gfx.TextureDesc{Label: "air.history", Width: (t.bw + 1) / 2, Height: (t.bh + 1) / 2, Format: hdrFormat, Usage: gfx.TextureRenderTarget | gfx.TextureSampled, Tag: gfx.MemRenderTarget}
		var err error
		if s.color == 0 {
			if s.color, err = r.dev.CreateTexture(&desc); err != nil {
				return err
			}
		}
		desc.Label, desc.Format = "air.depth", gfx.DepthFormatDefault
		if s.depth, err = r.dev.CreateTexture(&desc); err != nil {
			return err
		}
	}
	dst := &h.frames[h.write]
	if dst.input == 0 {
		prev := &h.frames[1-h.write]
		b := airFilterPassBindings{RawAir: t.volume.air, RawDepth: t.depth, PriorAir: prev.color, PriorDepth: prev.depth}
		id, err := r.dev.CreateBindGroup(&gfx.BindGroupDesc{Label: "air.filter", Layout: r.lay.airFilterPass, Entries: b.entries()})
		if err != nil {
			return err
		}
		dst.input = id
	}
	h.pipe = pipe
	return nil
}

func (h *airFilter) fill(f *gpuFrame, v *gfx.View, frame uint64) {
	prev := h.last
	c := prev.camera
	h.next = airHistory{lamps: f.FogLamps, camera: lensHistory{frame, v.View, v.Proj, v.Lens.Origin, f.Viewport, v.Target},
		fog: f.AirColor, light: f.FogLight, shafts: f.SunShafts, clouds: f.CloudLayer, sun: f.SunColor, haze: f.Daylight, layer: f.FogLayer, direction: f.SunDir}
	f.AirFilter = mgl32.Vec4{0, 0, 1, 0}
	if c.frame == 0 || c.frame+1 != frame || v.Lens.Cut || c.target != v.Target || c.proj != v.Proj || c.size != f.Viewport ||
		prev.lamps != f.FogLamps || prev.fog != f.AirColor || prev.light != f.FogLight || prev.shafts != f.SunShafts || prev.clouds != f.CloudLayer || prev.sun != f.SunColor || prev.haze != f.Daylight ||
		prev.direction.Sub(f.SunDir).LenSqr() > .01 || prev.layer.Sub(f.FogLayer).LenSqr() > 4 {
		return
	}
	// Subtract floating origins in double precision. Motion blur is optional.
	o := v.Lens.Origin
	shift := mgl32.Translate3D(float32(o[0]-c.origin[0]), float32(o[1]-c.origin[1]), float32(o[2]-c.origin[2]))
	relative := c.view.Mul4(shift).Mul4(v.View.Inv())
	if relative.Col(3).Vec3().LenSqr() > 64 || relative[10] < .85 {
		return
	}
	f.PreviousClip = c.proj.Mul4(relative).Mul4(f.InvProj)
	// Rotate the rank tile through a low-discrepancy sequence.
	h.next.phase = prev.phase + .61803399
	if h.next.phase >= 1 {
		h.next.phase--
	}
	f.AirFilter[0], f.AirFilter[1] = .8, h.next.phase
}

func (h *airFilter) encode(ctx *gfx.PassContext, width, height uint32) {
	c := ctx.Cmds
	dst := h.frames[h.write]
	c.BeginPass(gfx.RenderPassDesc{Label: "atmosphere.filter", Color: gfx.ColorAttachment{Target: dst.color}, HasDepth: true, Depth: gfx.DepthAttachment{Target: dst.depth},
		Width: (width + 1) / 2, Height: (height + 1) / 2})
	c.SetPipeline(h.pipe)
	c.SetBindGroup(0, ctx.FrameGroup)
	c.SetBindGroup(1, dst.input)
	c.Draw(3, 1, 0, 0)
	c.EndPass()
	h.encoded = true
}

// Never promote stale, partial or unsubmitted data to the next frame.
func (h *airFilter) finish(ok bool) {
	if h.encoded && ok {
		h.write = 1 - h.write
		h.last = h.next
	} else {
		h.last = airHistory{}
	}
	h.encoded = false
}

const noiseSize = 32

// Build a deterministic blue-noise rank tile once at renderer creation.
// Fill the least crowded location on a torus, accumulating Gaussian
// neighbourhood density. Every byte value gets exactly four texels.
func blueNoise() []byte {
	const n = noiseSize
	var density [n * n]float64
	var weight [n * n]float64
	var used [n * n]bool
	data := make([]byte, n*n)
	seed := uint32(73)
	for i := range density {
		x, y := i%n, i/n
		x, y = min(x, n-x), min(y, n-y)
		weight[i] = math.Exp(-float64(x*x+y*y) / 4.5)
		seed = 1664525*seed + 1013904223
		density[i] = float64(seed) * 1e-14
	}
	for rank := range data {
		best := -1
		for i := range density {
			if !used[i] && (best < 0 || density[i] < density[best]) {
				best = i
			}
		}
		used[best] = true
		data[best] = byte(rank * 256 / len(data))
		for i := range density {
			dx, dy := (i-best)&(n-1), (i/n-best/n)&(n-1)
			density[i] += weight[dy*n+dx]
		}
	}
	return data
}
