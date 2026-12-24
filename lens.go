package render

import (
	"math"

	"github.com/go-gl/mathgl/mgl32"

	"github.com/trogonengine/core/contracts/gfx"
)

// Programs of auto exposure and depth of field (lens.wgsl).
const (
	exposureTiles  = "god3.exposure_tiles"
	exposureShader = "god3.exposure"
	exposureKeep   = "god3.exposure_keep"
	gatherShader   = "god3.dof_gather"
	focusShader    = "god3.dof"
)

// tonemapLens is the tone mapper's feature bit of views with a lens.
const tonemapLens uint32 = 16

const (
	exposureGrid = 16    // TILES in lens.wgsl
	sensorHeight = 0.024 // metres
	// maxBlur is the largest blur radius as a share of the view's height.
	maxBlur = 0.02
)

func exposureKey(shader string) gfx.PipelineKey { return fullscreenKey(shader, 0, hdrFormat) }

func focusKey() gfx.PipelineKey {
	k := fullscreenKey(focusShader, 0, hdrFormat)
	k.Blend = gfx.BlendAlpha
	return k
}

// lensTargets are a view's objects for its [gfx.Lens], made when first
// needed. The exposure outlives a change of the view's size.
type lensTargets struct {
	exposure, next gfx.TextureID // one texel each: in use, and being measured
	parts          gfx.TextureID // the image's luminance in a coarse grid
	measure, keep  gfx.BindGroupID
	measured       bool // exposure holds a measurement

	tiles   gfx.BindGroupID
	blur    gfx.TextureID // half size
	gather  gfx.BindGroupID
	focus   gfx.BindGroupID
	post    gfx.BindGroupID // the tone mapper's group with the exposure
	postAir gfx.TextureID
	postHUD bool // post binds the HUD's picture
}

// resize frees what depends on the view's size: the groups, which all bind
// its depth, and the blurred image.
func (l *lensTargets) resize(r *Renderer) {
	for _, g := range []*gfx.BindGroupID{&l.tiles, &l.measure, &l.keep, &l.gather, &l.focus, &l.post} {
		r.Defer(g.Resource())
		*g = 0
	}
	r.Defer(l.blur.Resource())
	l.blur = 0
}

func (l *lensTargets) free(r *Renderer) {
	l.resize(r)
	r.Defer(l.parts.Resource())
	r.Defer(l.exposure.Resource())
	r.Defer(l.next.Resource())
	*l = lensTargets{}
}

// fillLens writes the view's lens into r.frame. Values that are not finite
// or out of range are left out.
func (r *Renderer) fillLens(p *gfx.FramePacket, v *gfx.View, t *viewTargets) {
	l := &v.Lens
	f := &r.frame
	unit := func(x float32) float32 {
		if !finite(x) {
			return 0
		}
		return min(max(x, 0), 1)
	}
	sensor := float32(sensorHeight)
	if v.Optics.SensorHeight > 0 && finite(v.Optics.SensorHeight) {
		sensor = v.Optics.SensorHeight
	}
	if v.Optics.Gain > 0 && finite(v.Optics.Gain) {
		f.Env[1] *= v.Optics.Gain
	}
	if r.cfg.ToneCurve == ToneAgX {
		f.Grade[0] = 1
	}
	f.Optics = mgl32.Vec4{v.Optics.Distortion, v.Optics.Glare, v.Optics.Meter}
	if v.Optics.UseCurve {
		f.Optics[3] = 1
		for i, rgb := range v.Optics.Curve {
			f.ToneCurve[i] = rgb.Vec4(1)
		}
	}
	if t.outFormat == hdrFormat || t.outFormat == gfx.FormatRGB10A2Unorm {
		d := r.cfg.Display
		f.Display = mgl32.Vec4{d.PaperWhite / d.Peak, d.Peak / 80, d.UI / 80}
		if t.outFormat == gfx.FormatRGB10A2Unorm {
			f.Display[3] = 1
		}
	}
	f.Lens = mgl32.Vec4{unit(l.Vignette), unit(l.Grain), float32(p.Frame & 0xffff)}
	if l.AutoExposure {
		lo, hi := l.MinEV, l.MaxEV
		if !finite(lo, hi) || lo > hi || lo == 0 && hi == 0 {
			lo, hi = -4, 4
		}
		f.Lens[3] = 1
		share := func(speed, def float32) float32 {
			if !t.lens.measured {
				return 1
			}
			if !(speed > 0) {
				speed = def
			}
			s := float32(-math.Expm1(-float64(speed) * float64(max(p.Elapsed, 0))))
			if !finite(s) {
				return 1
			}
			return s
		}
		f.Exposure = mgl32.Vec4{lo, hi, share(l.SpeedUp, 3), share(l.SpeedDown, 1)}
	} else {
		t.lens.measured = false
	}
	if l.FStop > 0 && l.FocusDistance > 0 && v.Clip == (mgl32.Vec4{}) && finite(l.FStop, l.FocusDistance) && !r.low() && v.Proj[5] > 0 {
		// The thin lens: the focal length that gives the view's angle on the
		// sensor, and the disk a point at infinity spreads to.
		focal := sensor / 2 * v.Proj[5]
		focus := max(l.FocusDistance, focal*1.01)
		disk := focal * focal / (l.FStop * (focus - focal))
		h := float32(t.h)
		f.Focus = mgl32.Vec4{focus, disk / 2 / sensor * h, max(maxBlur*h, 1)}
		if iris := v.Optics.Iris; iris != (gfx.Iris{}) && validIris(iris) {
			squeeze := iris.Squeeze
			if squeeze == 0 {
				squeeze = 1
			}
			f.Iris = mgl32.Vec4{float32(iris.Blades), iris.Rotation, iris.Roundness, squeeze}
			f.Focus[3] = iris.CatEye
		}
	}
}

// lensOn reports whether the tone mapper applies a lens to this view.
func (r *Renderer) lensOn() bool {
	return r.frame.Balance[0] > 0 || r.frame.Lens[1] > 0 || r.frame.Lens[3] > 0
}

func (r *Renderer) lensTexture(label string, w, h uint32) (gfx.TextureID, error) {
	return r.dev.CreateTexture(&gfx.TextureDesc{Label: label, Width: w, Height: h, Format: hdrFormat,
		Usage: gfx.TextureRenderTarget | gfx.TextureSampled, Tag: gfx.MemRenderTarget})
}

func (r *Renderer) lensGroup(label string, src, last gfx.TextureID) (gfx.BindGroupID, error) {
	b := lensPassBindings{LensSrc: src, LensDepth: r.cur.depth, LensSampler: r.shared.clampSampler, LensLast: last}
	return r.dev.CreateBindGroup(&gfx.BindGroupDesc{Label: label, Layout: r.lay.lensPass, Entries: b.entries()})
}

// lensPass measures the exposure and blurs what is out of focus, on the
// finished HDR image.
type lensPass struct{ r *Renderer }

func (lensPass) Name() string     { return "lens" }
func (lensPass) OwnTargets() bool { return true }

func (p lensPass) Encode(ctx *gfx.PassContext) error {
	if p.r.frame.Lens[3] > 0 {
		if err := p.measure(ctx); err != nil {
			return err
		}
	}
	if p.r.frame.Focus[1] > 0 {
		return p.defocus(ctx)
	}
	return nil
}

func (p lensPass) draw(ctx *gfx.PassContext, label string, pipe gfx.PipelineID, group gfx.BindGroupID, target gfx.TextureID, load gfx.LoadOp, w, h uint32) {
	c := ctx.Cmds
	c.BeginPass(gfx.RenderPassDesc{Label: label, Color: gfx.ColorAttachment{Target: target, Load: load}, Width: w, Height: h})
	c.SetPipeline(pipe)
	c.SetBindGroup(0, ctx.FrameGroup)
	c.SetBindGroup(1, group)
	c.Draw(3, 1, 0, 0)
	c.EndPass()
}

func (p lensPass) measure(ctx *gfx.PassContext) error {
	r, t := p.r, p.r.cur
	l := &t.lens
	var err error
	if l.exposure == 0 {
		if l.exposure, err = r.lensTexture("exposure", 1, 1); err != nil {
			return err
		}
		r.Defer(l.post.Resource()) // it binds a stand-in
		l.post = 0
	}
	if l.next == 0 {
		if l.next, err = r.lensTexture("exposure.next", 1, 1); err != nil {
			return err
		}
	}
	if l.parts == 0 {
		if l.parts, err = r.lensTexture("exposure.tiles", exposureGrid, exposureGrid); err != nil {
			return err
		}
	}
	if l.keep == 0 {
		if l.keep, err = r.lensGroup("exposure.keep", l.next, r.shared.white); err != nil {
			return err
		}
	}
	if l.measure == 0 {
		if l.measure, err = r.lensGroup("exposure.measure", l.parts, l.exposure); err != nil {
			return err
		}
	}
	if l.tiles == 0 {
		if l.tiles, err = r.lensGroup("exposure.tiles", t.hdr, r.shared.white); err != nil {
			return err
		}
	}
	tiles, ok0, f0 := r.optional(exposureKey(exposureTiles))
	measure, ok1, f1 := r.optional(exposureKey(exposureShader))
	keep, ok2, f2 := r.optional(exposureKey(exposureKeep))
	if f0 || f1 || f2 {
		return errBuiltinFailed
	}
	if !ok0 || !ok1 || !ok2 {
		return nil
	}
	p.draw(ctx, "exposure.tiles", tiles, l.tiles, l.parts, gfx.LoadClear, exposureGrid, exposureGrid)
	p.draw(ctx, "exposure", measure, l.measure, l.next, gfx.LoadClear, 1, 1)
	p.draw(ctx, "exposure.keep", keep, l.keep, l.exposure, gfx.LoadClear, 1, 1)
	l.measured = true
	return nil
}

func (p lensPass) defocus(ctx *gfx.PassContext) error {
	r, t := p.r, p.r.cur
	l := &t.lens
	var err error
	if l.blur == 0 {
		if l.blur, err = r.lensTexture("dof", (t.bw+1)/2, (t.bh+1)/2); err != nil {
			return err
		}
	}
	if l.gather == 0 {
		if l.gather, err = r.lensGroup("dof.gather", t.hdr, r.shared.white); err != nil {
			return err
		}
	}
	if l.focus == 0 {
		if l.focus, err = r.lensGroup("dof", l.blur, r.shared.white); err != nil {
			return err
		}
	}
	gather, ok1, f1 := r.optional(exposureKey(gatherShader))
	focus, ok2, f2 := r.optional(focusKey())
	if f1 || f2 {
		return errBuiltinFailed
	}
	if !ok1 || !ok2 {
		return nil
	}
	p.draw(ctx, "dof.gather", gather, l.gather, l.blur, gfx.LoadClear, (t.w+1)/2, (t.h+1)/2)
	p.draw(ctx, "dof", focus, l.focus, t.hdr, gfx.LoadKeep, t.w, t.h)
	return nil
}

// lensPost returns the tone mapper's pipeline and group for a view with a
// lens. ok is false until everything it needs is built: the view is then
// shown without its lens.
func (r *Renderer) lensPost(t *viewTargets) (pipe gfx.PipelineID, group gfx.BindGroupID, ok bool, err error) {
	if !r.lensOn() && !t.look.on || r.frame.Lens[3] > 0 && !t.lens.measured {
		return 0, 0, false, nil
	}
	key := r.tonemapKey(t.outFormat)
	if r.spatial() || t.look.style.on() {
		key = r.edgeInputKey()
	}
	key.Features |= tonemapLens
	if t.look.on {
		var failed bool
		if pipe, ok, failed = r.optional(r.fogLightKey(lookKey(key))); failed {
			return 0, 0, false, errBuiltinFailed
		}
		if ok {
			if _, err := r.lookGroup(t); err != nil {
				return 0, 0, false, err
			}
			t.look.ready = true
		} else if !r.lensOn() {
			return 0, 0, false, nil
		}
	}
	if !ok {
		var failed bool
		if pipe, ok, failed = r.optional(r.fogLightKey(key)); failed {
			return 0, 0, false, errBuiltinFailed
		}
		if !ok {
			return 0, 0, false, nil
		}
	}
	l := &t.lens
	hud := t.surface && r.hud.scale > 0
	air := r.shared.white
	if t.volume.pipe != 0 {
		air = t.volume.air
	}
	if l.post != 0 && (l.postHUD != hud || l.postAir != air) {
		r.Defer(l.post.Resource())
		l.post = 0
	}
	binding := &l.post
	if h := t.volume.filter; t.volume.pipe != 0 && h != nil && h.pipe != 0 {
		// The temporal air buffer alternates each submission. Cache both
		// lens bindings so the ping-pong does not allocate every frame.
		dst := &h.frames[h.write]
		if l.exposure != dst.exposure {
			r.Defer(dst.lens.Resource())
			r.Defer(dst.lensHUD.Resource())
			dst.lens, dst.lensHUD, dst.exposure = 0, 0, l.exposure
		}
		air, binding = dst.color, &dst.lens
		if hud {
			binding = &dst.lensHUD
		}
	}
	if *binding == 0 {
		b := r.postBindings(t, r.shared.white)
		b.AirBuffer = air
		if hud {
			b.Prompt = r.hud.texture
		}
		if l.exposure != 0 {
			b.AutoExposure = l.exposure
		}
		if *binding, err = r.dev.CreateBindGroup(&gfx.BindGroupDesc{Label: "lens.post", Layout: r.lay.postPass, Entries: b.entries()}); err != nil {
			return 0, 0, false, err
		}
		if binding == &l.post {
			l.postAir = air
			l.postHUD = hud
		}
	}
	return pipe, *binding, true, nil
}
