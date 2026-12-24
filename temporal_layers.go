package render

import (
	"sort"

	"github.com/trogonengine/core/contracts/gfx"
)

// Two post-pass groups each supply a pair of layers to the merge and
// composition shaders. Keep the nearest three mesh boundaries, folding
// any additional draws into the rearmost history.
const maxTemporalLayers = 4

type transparentHistory struct {
	below           layerSnapshot
	motion, weights gfx.TextureID
	color           [2]gfx.TextureID
	resolve         [2][2]gfx.BindGroupID
	owner, previous uint64
}

type layerSnapshot struct {
	hdr  gfx.TextureID
	post [2]motionLens
}

type temporalLayers struct {
	solid       gfx.TextureID
	opaque      [2]gfx.TextureID
	panes       [maxTemporalLayers]transparentHistory // back to front
	merge       [maxTemporalLayers]gfx.BindGroupID
	compose     [2][maxTemporalLayers]gfx.BindGroupID
	count, last int
	split       bool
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
	for i := range l.panes {
		h := &l.panes[i]
		for _, pair := range h.resolve {
			for _, b := range pair {
				r.Defer(b.Resource())
			}
		}
		for _, b := range h.below.post {
			r.Defer(b.group.Resource())
		}
	}
	// A grade or resolve binding can refer to another pane's surfaces.
	// Retire the bindings for all panes before releasing any textures.
	for i := range l.panes {
		h := &l.panes[i]
		for _, id := range h.color {
			r.Defer(id.Resource())
		}
		r.Defer(h.motion.Resource())
		r.Defer(h.weights.Resource())
		r.Defer(h.below.hdr.Resource())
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
	// A painted picture has no layers left to tell apart.
	if !r.temporal() || r.adapter.Upscale != nil || r.cur.look.style.draws() || len(r.motion.blended)+len(r.motion.particles.runs) == 0 {
		return nil
	}
	if err := r.captureTemporalLayer(ctx, &l.panes[0].below); err != nil {
		return err
	}
	l.count = 1
	for i := range l.panes {
		l.panes[i].owner = 0
	}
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
	drawLayer(ctx, "taa.snapshot", s.hdr, pipe, t.postGroup, t.w, t.h)
	return nil
}

func drawLayer(ctx *gfx.PassContext, label string, target gfx.TextureID, pipe gfx.PipelineID, group gfx.BindGroupID, w, h uint32, more ...gfx.BindGroupID) {
	c := ctx.Cmds
	c.BeginPass(gfx.RenderPassDesc{Label: label, Color: gfx.ColorAttachment{Target: target, Load: gfx.LoadClear}, Width: w, Height: h})
	c.SetPipeline(pipe)
	c.SetBindGroup(0, ctx.FrameGroup)
	c.SetBindGroup(1, group)
	for i, g := range more {
		if g != 0 {
			c.SetBindGroup(uint32(2+i), g)
		}
	}
	c.Draw(3, 1, 0, 0)
	c.EndPass()
}

// Consecutive entries in cuts delimit one layer in sorted colour order.
// len(draws) terminates the final range, even with no tracked surfaces.
func (l *temporalLayers) divide(r *Renderer, ctx *gfx.PassContext, draws []transparentDraw) [maxTemporalLayers]int {
	cuts := [maxTemporalLayers]int{len(draws)}
	if !l.split {
		return cuts
	}
	m := &r.motion
	q := &m.particles
	seen := false
	for i, d := range draws {
		if d.group <= plumeGroup {
			continue
		}
		if d.group < 0 {
			if len(q.records) > 0 && q.records[r.quadLayers[d.first].index].count > 0 {
				seen = true
			}
			continue
		}
		if r.resident.indirect(r.blended[d.group]) {
			// A GPU-ordered draw cannot be split at a CPU instance boundary.
			l.count = 1
			return [maxTemporalLayers]int{len(draws)}
		}
		id := ctx.Packet.Instances[d.packet].MotionID
		if !m.next[id].blended {
			continue
		}
		if seen {
			if l.count == maxTemporalLayers {
				copy(cuts[:], cuts[1:])
			} else {
				l.count++
			}
			cuts[l.count-2] = i
		}
		seen = true
	}
	if l.count == 1 {
		return cuts
	}
	cuts[l.count-1] = len(draws)

	// Motion is uploaded in batch order. Rebuild draw ranges per eye,
	// preserving colour order in the overflow group as well. Instances
	// sharing a mesh and material can span several different captures.
	for i := range l.count {
		m.layerBatches[i] = m.layerBatches[i][:0]
		q.layers[i] = q.layers[i][:0]
	}
	layer := 0
	var lastEnd uint32
	for i, d := range draws {
		if i == cuts[layer] {
			layer++
		}
		if d.group < 0 {
			if len(q.records) > 0 {
				if rec := q.records[r.quadLayers[d.first].index]; rec.count > 0 {
					// The overflow layer can contain meshes on both sides
					// of a particle. Keep its position in the motion pass.
					rec.before = len(m.layerBatches[layer])
					q.appendLayer(layer, rec)
					lastEnd = 0
				}
			}
			continue
		}
		id := ctx.Packet.Instances[d.packet].MotionID
		pose := m.next[id]
		if !pose.blended {
			continue
		}
		l.panes[layer].owner = id
		// The record came from add, so one of these disjoint, ascending
		// ranges necessarily contains it. Skip the search on a shared batch.
		slot := pose.record
		batches := m.layerBatches[layer]
		if n := len(batches); n > 0 {
			last := &batches[n-1]
			if last.first+last.count == slot && slot < lastEnd {
				last.count++
				continue
			}
		}
		j := sort.Search(len(m.blended), func(j int) bool { return m.blended[j].first+m.blended[j].count > slot })
		b := m.blended[j]
		lastEnd = b.first + b.count
		b.first, b.count = slot, 1
		m.layerBatches[layer] = append(batches, b)
	}
	return cuts
}

func (r *Renderer) layerGroup(t *viewTargets, id *gfx.BindGroupID, a, b, c, d, e gfx.TextureID) error {
	if *id != 0 {
		return nil
	}
	g := layersPassBindings{Hdr: a, Bloom: b, Prompt: c, AirBuffer: d, AutoExposure: e}
	bg, err := r.dev.CreateBindGroup(&gfx.BindGroupDesc{Label: "taa.layers", Layout: r.lay.layersPass, Entries: g.entries()})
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
	layerExtraPair
)

func (r *Renderer) runLayer(ctx *gfx.PassContext, label string, target gfx.TextureID, group, extra gfx.BindGroupID, features uint32, w, h uint32) (bool, error) {
	pipe, ok, failed := r.ready(fullscreenKey(layerShader, features, hdrFormat))
	if failed {
		return false, errBuiltinFailed
	}
	if !ok {
		return false, nil
	}
	if extra == 0 {
		extra = group
	}
	drawLayer(ctx, label, target, pipe, group, w, h, extra)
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
	for i := range l.count {
		b, q := r.motion.blended, r.motion.particles.runs
		if l.count > 1 {
			b, q = r.motion.layerBatches[i], r.motion.particles.layers[i]
		}
		if ok, err := r.transparentMotion(ctx, t, &l.panes[i], b, q); !ok {
			return false, err
		}
	}
	return r.combineLayers(ctx, t, layerMerge)
}

// One or two nearest layers use group 1. If present, the two farthest
// layers use group 2. A view with three or four panes can reuse the same
// rear bind group that a two-pane view uses as its only group.
func (r *Renderer) combineLayers(ctx *gfx.PassContext, t *viewTargets, mode uint32) (bool, error) {
	h := &t.taa
	l := &h.layers
	label, target, base, w, height, groups := "motion.merge", h.velocity, l.solid, t.w, t.h, &l.merge
	if mode == layerCompose {
		label, target, base, w, height, groups = "taa.compose", h.frames[h.write].color, l.opaque[h.write], ctx.Width, ctx.Height, &l.compose[h.write]
	}
	input := func(i int) gfx.TextureID {
		if mode == layerCompose {
			return l.panes[i].color[h.write]
		}
		return l.panes[i].motion
	}
	bind := func(n int) error {
		rear, weights := r.shared.white, r.shared.white
		if n%2 == 0 {
			rear, weights = input(n-2), l.panes[n-2].weights
		}
		return r.layerGroup(t, &groups[n-1], base, input(n-1), l.panes[n-1].weights, rear, weights)
	}
	if err := bind(l.count); err != nil {
		return false, err
	}
	features := mode
	if l.count%2 == 0 {
		features |= layerDual
	}
	var extra gfx.BindGroupID
	if l.count > 2 {
		if err := bind(2); err != nil {
			return false, err
		}
		extra = groups[1]
		features |= layerExtraPair
	}
	return r.runLayer(ctx, label, target, groups[l.count-1], extra, features, w, height)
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

// Grade into write-side destinations that are still free. In back-to-front
// order the scratch images are the final output, the opaque history and the
// first two pane histories. Resolving in reverse order consumes each image
// before overwriting it, without an extra native-resolution allocation.
func (h *temporalTargets) graded(i int) gfx.TextureID {
	switch i {
	case 0:
		return h.frames[h.write].color
	case 1:
		return h.layers.opaque[h.write]
	default:
		return h.layers.panes[i-2].color[h.write]
	}
}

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
		for j := range l.count {
			if err := r.layerSurface(&l.panes[j].color[i], "taa.pane", t.nativeBW, t.nativeBH); err != nil {
				return false, err
			}
		}
	}
	for i := range l.count {
		s := &l.panes[i].below
		target, velocity := h.graded(i), l.solid
		if i > 0 {
			velocity = l.panes[i-1].motion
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
		more := []gfx.BindGroupID{t.airSamples, 0}
		if t.look.ready {
			more = []gfx.BindGroupID{t.look.group, t.airSamples}
		}
		if r.fsr() {
			more = nil
		}
		drawLayer(ctx, "taa.grade", target, pipe, group, ctx.Width, ctx.Height, more...)
	}
	return true, nil
}

// Peel each pane in display-linear space. The signed contribution includes
// reflection, refraction and the nonlinear part of the tone curve.
func (r *Renderer) resolveTransparentLayers(ctx *gfx.PassContext, t *viewTargets) (bool, error) {
	h := &t.taa
	l := &h.layers
	above := t.edges.color
	for i := l.count - 1; i >= 0; i-- {
		s := &l.panes[i]
		below := h.graded(i)
		// A pane is either topmost (complete scene above) or followed by
		// another pane (the next graded snapshot above).
		variant := 0
		if i+1 < l.count {
			variant = 1
		}
		g := &s.resolve[variant][h.write]
		if err := r.layerGroup(t, g, above, below, s.motion, s.weights, s.color[1-h.write]); err != nil {
			return false, err
		}
		var features uint32
		if l.count != l.last || s.previous != s.owner {
			features = layerReset
		}
		if ok, err := r.runLayer(ctx, "taa.pane", s.color[h.write], *g, 0, features, ctx.Width, ctx.Height); !ok {
			return false, err
		}
		above = below
	}
	return true, nil
}
