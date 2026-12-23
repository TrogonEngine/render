package render

import "github.com/trogonengine/core/contracts/gfx"

// The two ordered transparent layers share the camera and jitter sequence,
// but never sample each other's history. All surfaces are lazy per view.
type transparentHistory struct {
	motion, weights gfx.TextureID
	color           [2]gfx.TextureID
	resolve         [2][2]gfx.BindGroupID
}

type layerSnapshot struct {
	hdr  gfx.TextureID
	post [2]motionLens
}

type temporalLayers struct {
	background, rear layerSnapshot
	solid            gfx.TextureID
	opaque           [2]gfx.TextureID
	front, back      transparentHistory
	merge            [2]gfx.BindGroupID
	compose          [2][2]gfx.BindGroupID
	count, last      int
	split            bool
	first            [1]batch
}

func (l *temporalLayers) release(r *Renderer) {
	for _, b := range l.merge {
		r.Defer(b.Resource())
	}
	for _, pair := range l.compose {
		for _, b := range pair {
			r.Defer(b.Resource())
		}
	}
	for _, h := range []*transparentHistory{&l.front, &l.back} {
		for _, pair := range h.resolve {
			for _, b := range pair {
				r.Defer(b.Resource())
			}
		}
		for _, id := range h.color {
			r.Defer(id.Resource())
		}
		r.Defer(h.motion.Resource())
		r.Defer(h.weights.Resource())
	}
	for _, s := range []*layerSnapshot{&l.background, &l.rear} {
		for _, b := range s.post {
			r.Defer(b.group.Resource())
		}
		r.Defer(s.hdr.Resource())
	}
	for _, id := range l.opaque {
		r.Defer(id.Resource())
	}
	r.Defer(l.solid.Resource())
}

// A cut seeds every layer, even though MotionActive is false on that frame.
func (r *Renderer) beginTemporalLayers(ctx *gfx.PassContext) error {
	l := &r.cur.taa.layers
	l.count, l.split = 0, false
	if !r.temporal() || r.adapter.Upscale != nil || len(r.motion.blended)+len(r.motion.particles.runs) == 0 {
		return nil
	}
	if err := r.captureTemporalLayer(ctx, &l.background); err != nil {
		return err
	}
	l.count = 1
	b := r.motion.blended
	l.split = r.frame.OpticalBlend == 0 && len(b) > 0 && (len(b) > 1 || b[0].count > 1 || len(r.motion.particles.runs) > 0)
	return nil
}

func (r *Renderer) layerSurface(id *gfx.TextureID, label string, w, h uint32) error {
	if *id != 0 {
		return nil
	}
	tex, err := r.dev.CreateTexture(&gfx.TextureDesc{Label: label, Width: w, Height: h, Format: hdrFormat, Usage: gfx.TextureRenderTarget | gfx.TextureSampled | gfx.TextureCopySrc, Tag: gfx.MemRenderTarget})
	if err == nil {
		*id = tex
	}
	return err
}

func (r *Renderer) captureTemporalLayer(ctx *gfx.PassContext, s *layerSnapshot) error {
	t := r.cur
	if err := r.layerSurface(&s.hdr, "taa.snapshot", t.bw, t.bh); err != nil {
		return err
	}
	pipe, ready, failed := r.ready(refractionKey())
	if failed {
		return errBuiltinFailed
	}
	if !ready {
		return nil
	}
	if ctx.Samples > 1 {
		t.resolveScene(ctx.Cmds)
	}
	drawLayer(ctx, "taa.snapshot", s.hdr, pipe, t.postGroup, t.w, t.h, 0)
	return nil
}

func drawLayer(ctx *gfx.PassContext, label string, target gfx.TextureID, pipe gfx.PipelineID, group gfx.BindGroupID, w, h uint32, air gfx.BindGroupID) {
	c := ctx.Cmds
	c.BeginPass(gfx.RenderPassDesc{Label: label, Color: gfx.ColorAttachment{Target: target, Load: gfx.LoadClear}, Width: w, Height: h})
	c.SetPipeline(pipe)
	c.SetBindGroup(0, ctx.FrameGroup)
	c.SetBindGroup(1, group)
	if air != 0 {
		c.SetBindGroup(groupAirSamples, air)
	}
	c.Draw(3, 1, 0, 0)
	c.EndPass()
}

// The motion upload has its own instance order. Cut both streams at the
// last visible tracked mesh, including when two panes share one batch.
func (l *temporalLayers) divide(r *Renderer, ctx *gfx.PassContext, draws []transparentDraw) int {
	if !l.split {
		return -1
	}
	cut := -1
	var slot uint32
	particles := &r.motion.particles
	trackedBefore := false
	for i, d := range draws {
		if d.group < 0 {
			if len(particles.records) > 0 && particles.records[r.quadLayers[d.first].index].count > 0 {
				trackedBefore = true
			}
			continue
		}
		if r.resident.indirect(r.blended[d.group]) {
			continue
		}
		pose, ok := r.motion.next[ctx.Packet.Instances[d.packet].MotionID]
		if !ok || !pose.blended {
			continue
		}
		if cut >= 0 || trackedBefore {
			l.count = 2
		}
		cut, slot = i, pose.record
	}
	if l.count < 2 {
		return -1
	}
	particles.partition(r, draws, cut)
	r.motion.layerBatches = r.motion.layerBatches[:0]
	for _, b := range r.motion.blended {
		end := b.first + b.count
		if slot < b.first || slot >= end {
			r.motion.layerBatches = append(r.motion.layerBatches, b)
			continue
		}
		l.first[0] = b
		l.first[0].first, l.first[0].count = slot, 1
		if slot > b.first {
			b.count = slot - b.first
			r.motion.layerBatches = append(r.motion.layerBatches, b)
		}
		if slot+1 < end {
			b.first, b.count = slot+1, end-slot-1
			r.motion.layerBatches = append(r.motion.layerBatches, b)
		}
	}
	return cut
}

func (r *Renderer) layerGroup(t *viewTargets, id *gfx.BindGroupID, a, b, c, d, e gfx.TextureID) error {
	if *id != 0 {
		return nil
	}
	g := r.postBindings(t, c)
	g.Hdr, g.Bloom, g.AirBuffer, g.AutoExposure = a, b, d, e
	bg, err := r.dev.CreateBindGroup(&gfx.BindGroupDesc{Label: "taa.layers", Layout: r.lay.postPass, Entries: g.entries()})
	if err == nil {
		*id = bg
	}
	return err
}

const (
	layerCompose uint32 = 1 << iota
	layerDual
	layerReset
	layerMerge
)

func (r *Renderer) runLayer(ctx *gfx.PassContext, label string, target gfx.TextureID, group gfx.BindGroupID, features uint32, w, h uint32) (bool, error) {
	pipe, ok, failed := r.ready(fullscreenKey(layerShader, features, hdrFormat))
	if failed {
		return false, errBuiltinFailed
	}
	if !ok {
		return false, nil
	}
	drawLayer(ctx, label, target, pipe, group, w, h, 0)
	return true, nil
}

func (r *Renderer) drawLayerMotion(ctx *gfx.PassContext, t *viewTargets) (bool, error) {
	l := &t.taa.layers
	if err := r.layerSurface(&l.solid, "motion.opaque", t.bw, t.bh); err != nil {
		return false, err
	}
	if ok, err := r.drawMotionPass(ctx, t, l.solid, false, r.motion.batches, nil, nil); !ok {
		return false, err
	}
	front := r.motion.blended
	quads := r.motion.particles.runs
	rear, weights := r.shared.white, r.shared.white
	features := layerMerge
	if l.count == 2 {
		if ok, err := r.transparentMotion(ctx, t, &l.back, r.motion.layerBatches, r.motion.particles.back); !ok {
			return false, err
		}
		front = l.first[:]
		quads = r.motion.particles.front
		rear, weights = l.back.motion, l.back.weights
		features |= layerDual
	}
	if ok, err := r.transparentMotion(ctx, t, &l.front, front, quads); !ok {
		return false, err
	}
	g := &l.merge[l.count-1]
	if err := r.layerGroup(t, g, l.front.motion, l.front.weights, l.solid, rear, weights); err != nil {
		return false, err
	}
	return r.runLayer(ctx, "motion.merge", t.taa.velocity, *g, features, t.w, t.h)
}

func (r *Renderer) transparentMotion(ctx *gfx.PassContext, t *viewTargets, h *transparentHistory, b []batch, q []particleMotionRun) (bool, error) {
	if err := r.layerSurface(&h.motion, "motion.transparent", t.bw, t.bh); err != nil {
		return false, err
	}
	if err := r.layerSurface(&h.weights, "motion.opacity", t.bw, t.bh); err != nil {
		return false, err
	}
	if ok, err := r.drawMotionPass(ctx, t, h.motion, false, nil, b, q); !ok {
		return false, err
	}
	return r.drawMotionPass(ctx, t, h.weights, true, nil, b, q)
}

// Grade the immutable captures with the same lens, exposure, atmosphere
// and upscaler as the final scene. Reuse the two write-side destinations
// as scratch until the transparent histories have consumed both images.
func (r *Renderer) gradeTemporalLayers(ctx *gfx.PassContext, t *viewTargets, input gfx.PipelineID, lens bool) (bool, error) {
	h := &t.taa
	l := &h.layers
	for i := range h.frames {
		if err := r.layerSurface(&h.frames[i].color, "taa.history", t.nativeBW, t.nativeBH); err != nil {
			return false, err
		}
		if err := r.layerSurface(&l.opaque[i], "taa.opaque", t.nativeBW, t.nativeBH); err != nil {
			return false, err
		}
	}
	for i, s := range []*layerSnapshot{&l.background, &l.rear} {
		if i == l.count {
			break
		}
		target, velocity := h.frames[h.write].color, l.solid
		if i == 1 {
			target, velocity = l.opaque[h.write], l.back.motion
		}
		group, err := r.layerLensGroup(t, lens, s.hdr, velocity, &s.post)
		if err != nil {
			return false, err
		}
		pipe := input
		if r.fsr() {
			easu, ok, failed := r.ready(easuKey())
			if failed {
				return false, errBuiltinFailed
			}
			if !ok {
				return false, nil
			}
			if err := r.encodeLow(ctx, t, input, group); err != nil {
				return false, err
			}
			pipe, group = easu, t.edges.upscale
		}
		drawLayer(ctx, "taa.grade", target, pipe, group, ctx.Width, ctx.Height, t.airSamples)
	}
	return true, nil
}

// Peel each pane in display-linear space. The signed contribution includes
// reflection, refraction and the nonlinear part of the tone curve.
func (r *Renderer) resolveTransparentLayers(ctx *gfx.PassContext, t *viewTargets) (bool, error) {
	h := &t.taa
	l := &h.layers
	below := h.frames[h.write].color
	if l.count == 2 {
		if ok, err := r.resolvePane(ctx, t, &l.back, l.opaque[h.write], below, 0); !ok {
			return false, err
		}
		below = l.opaque[h.write]
	}
	return r.resolvePane(ctx, t, &l.front, t.edges.color, below, l.count-1)
}

func (r *Renderer) resolvePane(ctx *gfx.PassContext, t *viewTargets, s *transparentHistory, above, below gfx.TextureID, variant int) (bool, error) {
	for i := range s.color {
		if err := r.layerSurface(&s.color[i], "taa.pane", t.nativeBW, t.nativeBH); err != nil {
			return false, err
		}
	}
	h := &t.taa
	g := &s.resolve[variant][h.write]
	if err := r.layerGroup(t, g, above, below, s.motion, s.weights, s.color[1-h.write]); err != nil {
		return false, err
	}
	var features uint32
	if h.layers.count != h.layers.last {
		features = layerReset
	}
	return r.runLayer(ctx, "taa.pane", s.color[h.write], *g, features, ctx.Width, ctx.Height)
}

func (r *Renderer) composeTemporalLayers(ctx *gfx.PassContext, t *viewTargets) (bool, error) {
	h := &t.taa
	l := &h.layers
	rear, weights := r.shared.white, r.shared.white
	features := layerCompose
	if l.count == 2 {
		rear, weights = l.back.color[h.write], l.back.weights
		features |= layerDual
	}
	g := &l.compose[l.count-1][h.write]
	if err := r.layerGroup(t, g, l.opaque[h.write], l.front.color[h.write], l.front.weights, rear, weights); err != nil {
		return false, err
	}
	return r.runLayer(ctx, "taa.compose", h.frames[h.write].color, *g, features, ctx.Width, ctx.Height)
}
