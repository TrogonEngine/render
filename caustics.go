package render

import (
	"bytes"
	"cmp"
	"fmt"
	"math"
	"slices"

	"github.com/go-gl/mathgl/mgl32"

	"github.com/trogonengine/core/contracts/gfx"
)

// Light focused by glass and polished metal (gfx.Caustics). A compute pass
// traces photons from the sun and the lamps at the objects that can bend
// their light, a raster pass draws each one as a disc where it lands, and a
// filter accumulates the picture over frames. docs/caustics.md describes
// the parts.

const (
	causticShader = "trogon.caustics"
	causticSplat  = "trogon.caustic_splat"

	// The buffer's layout is in shaders/caustics_data.wgsl.
	causticPairsAt     = 36
	causticPairWords   = 8
	causticPhotonsAt   = 1024
	causticPhotonWords = 8
	causticPixelWords  = 2 * 3
	causticGroup       = 64 // photons in a workgroup, which serves one pair

	causticMaxPhotons = 1 << 20
	causticMaxCasters = 24
	causticMaxLamps   = 4 // besides the sun
	causticMaxRadius  = 20
	causticRough      = .35 // as in caustics_trace.wgsl
	causticStill      = 64  // frames kept while nothing moves
	causticMoving     = 6

	passCaustics    gfx.PassOrder = 193
	passCausticsAdd gfx.PassOrder = 206
)

type causticPipelines struct {
	trace          [2]gfx.PipelineID // portable, native
	filter         gfx.PipelineID
	failed, warned bool
	casters        []causticCaster
	lamps          []causticLamp
}

// causticTargets is a view's working memory and history.
type causticTargets struct {
	on       bool
	buf      gfx.BufferID
	splats   gfx.TextureID
	own      gfx.TextureID // surface buffer, unless traced lighting has one
	surface  gfx.TextureID // the one bound in draw
	draw     gfx.BindGroupID
	filter   gfx.BindGroupID
	trace    [2]rayTraceGroup
	budget   uint32
	photons  uint32
	pairs    int
	still    int
	flip     uint32
	last     pixelGICamera
	next     pixelGICamera
	scene    []byte // what lights and casters looked like
	seen     []byte
	head     []byte
	casters  []uint32 // glass whose straight shadow the caustics replace
	lamps    []uint32
	sun      bool
	strength float32
	split    bool
}

type causticCaster struct {
	slot   uint32 // in the ray scene
	sphere mgl32.Vec4
	worth  float32
	glass  bool
}

type causticLamp struct {
	index int // -1 is the sun
	worth float32
}

// CausticsActive reports whether the last frame traced caustics for view i.
func (r *Renderer) CausticsActive(i int) bool {
	return i >= 0 && i < len(r.views) && r.views[i].rtOn && r.views[i].caustics.on
}

func causticBytes(w, h, photons uint32) uint64 {
	return 4 * (causticPhotonsAt + uint64(photons)*causticPhotonWords + uint64(w)*uint64(h)*causticPixelWords)
}

func (r *Renderer) checkCaustics(t *viewTargets, v *gfx.View, photons uint32) error {
	l := &r.limits
	most := min(l.MaxBufferSize, l.MaxStorageBufferBindingSize)
	switch n := causticBytes(t.bw, t.bh, photons); {
	case r.msaa():
		return fmt.Errorf("%w: caustics need a scene without multisampling", gfx.ErrUnsupported)
	case v.Proj[15] != 0:
		return fmt.Errorf("%w: caustics need a perspective view", gfx.ErrUnsupported)
	case !r.dev.Caps().Backend.DesktopCompute():
		return fmt.Errorf("%w: caustics need a desktop GPU backend", gfx.ErrUnsupported)
	case n > most:
		return fmt.Errorf("%w: %dx%d needs %d bytes, storage capacity %d", gfx.ErrUnsupported, t.bw, t.bh, n, most)
	case max((t.bw+7)/8, (t.bh+7)/8, photons/causticGroup) > uint32(min(l.MaxComputeWorkgroupsPerDimension, math.MaxUint32)):
		return fmt.Errorf("%w: %dx%d exceeds MaxComputeWorkgroupsPerDimension", gfx.ErrUnsupported, t.bw, t.bh)
	}
	return nil
}

func (r *Renderer) buildCaustics() error {
	p := &r.caustics
	idx, native := 0, r.rt.native.active
	groups := []gfx.BindGroupLayoutID{r.lay.frame, r.lay.rtCompute}
	if native {
		idx = 1
		groups = append(groups, r.rt.native.layout)
	}
	build := func(dst *gfx.PipelineID, file, entry string, x, y uint64, native bool, groups []gfx.BindGroupLayoutID) error {
		if *dst != 0 {
			return nil
		}
		if err := r.checkWorkgroup("caustics", x, y); err != nil {
			return err
		}
		sh, err := r.rayProgram(file, native, true) // painted clouds shade the sun
		if err != nil {
			return err
		}
		defer r.Defer(sh.Resource())
		*dst, err = r.dev.CreateComputePipeline(&gfx.ComputePipelineDesc{Label: "caustics." + entry, Shader: sh, Entry: entry, BindGroupLayouts: groups})
		return err
	}
	if err := build(&p.trace[idx], "caustics_trace.wgsl", "cs_photons", causticGroup, 1, native, groups); err != nil {
		return err
	}
	return build(&p.filter, "caustics_filter.wgsl", "cs_accumulate", 8, 8, false, []gfx.BindGroupLayoutID{r.lay.frame, r.lay.caustics})
}

func (p *causticPipelines) free(r *Renderer) {
	for _, id := range []gfx.PipelineID{p.trace[0], p.trace[1], p.filter} {
		r.Defer(id.Resource())
	}
	*p = causticPipelines{}
}

func causticSplatKey() gfx.PipelineKey {
	k := fullscreenKey(causticSplat, 0, hdrFormat)
	k.Topology, k.Blend = gfx.TriangleStrip, gfx.BlendAdditive
	return k
}

func causticKey() gfx.PipelineKey {
	k := fullscreenKey(causticShader, 0, hdrFormat)
	k.Blend = gfx.BlendAdditive
	return k
}

// prepareCaustics chooses the view's lights and casters and makes or drops
// its memory, before the frame uniform is filled.
func (r *Renderer) prepareCaustics(p *gfx.FramePacket, v *gfx.View, t *viewTargets, i int) error {
	g := &t.caustics
	c := p.Environment.Caustics
	g.on = false
	g.casters, g.lamps, g.sun = g.casters[:0], g.lamps[:0], false
	strength := orOne(c.Strength)
	drop := func() error {
		if g.buf != 0 {
			g.free(r)
		}
		return nil
	}
	if c.Photons == 0 || !(strength > 0) || !finite(strength) || !r.rt.on || r.caustics.failed {
		return drop()
	}
	budget := max(uint32(4*causticGroup), min(c.Photons, causticMaxPhotons)) / causticGroup * causticGroup
	if err := r.checkCaustics(t, v, budget); err != nil {
		if !r.caustics.warned {
			r.caustics.warned = true
			r.log.Warn("render: caustics are off for this view", "err", err)
		}
		return drop()
	}
	eye := v.View.Inv().Col(3).Vec3()
	if !r.pickCaustics(p, eye) {
		return drop()
	}
	ready := t.path.mode != gfx.TracedLightOff || r.surfaceReady()
	for _, k := range [...]gfx.PipelineKey{causticSplatKey(), causticKey()} {
		if _, ok, _ := r.optional(k); !ok {
			ready = false
		}
	}
	if !ready {
		return nil
	}
	if err := r.buildCaustics(); err != nil {
		r.caustics.failed = true
		r.log.Error("render: caustics are off", "err", err)
		return drop()
	}
	if err := r.path.lights.prepare(r, p); err != nil {
		return err
	}
	if g.buf != 0 && g.budget != budget {
		g.free(r)
	}
	g.budget, g.strength, g.split = budget, strength, c.Dispersion
	if err := r.causticTargets(t, fmt.Sprintf("view%d", i)); err != nil {
		g.free(r)
		return err
	}
	g.on = true
	g.encodePairs(r, p, eye)
	return nil
}

// pickCaustics lists the lamps and objects most worth photons: strong light
// on a large caster near the eye.
func (r *Renderer) pickCaustics(p *gfx.FramePacket, eye mgl32.Vec3) bool {
	s, c := &r.rt, &r.caustics
	c.casters, c.lamps = c.casters[:0], c.lamps[:0]
	for slot, k := range s.tlas.order {
		i := s.instOrder[k]
		in := &p.Instances[i]
		m, ok := r.material(in.Material)
		if !ok || m.shadowless {
			continue
		}
		caster := causticCaster{slot: uint32(slot), sphere: r.spheres[i], worth: 1, glass: m.glass != nil && m.glass.words[2] < 0}
		if !caster.glass {
			if m.blend || m.emission[3] <= .5 || m.rough >= causticRough {
				continue
			}
			// Such a map often says that little of the object is metal.
			if m.rayMaps.MetallicRoughness != 0 {
				caster.worth = .25
			}
		}
		radius := caster.sphere[3]
		if !(radius > 0 && radius <= causticMaxRadius) {
			continue
		}
		caster.worth *= radius * radius / max(1, caster.sphere.Vec3().Sub(eye).LenSqr())
		c.casters = append(c.casters, caster)
	}
	if len(c.casters) == 0 {
		return false
	}
	slices.SortStableFunc(c.casters, func(a, b causticCaster) int { return cmp.Compare(b.worth, a.worth) })
	c.casters = c.casters[:min(len(c.casters), causticMaxCasters)]
	for i := range p.Lights[:min(len(p.Lights), pathMaxLights)] {
		l := &p.Lights[i]
		if isArea(l) {
			continue
		}
		worth := float32(0)
		for _, o := range c.casters {
			worth += causticWorth(l, o.sphere) * o.worth
		}
		if worth > 0 && finite(worth) {
			c.lamps = append(c.lamps, causticLamp{i, worth})
		}
	}
	slices.SortStableFunc(c.lamps, func(a, b causticLamp) int { return cmp.Compare(b.worth, a.worth) })
	c.lamps = c.lamps[:min(len(c.lamps), causticMaxLamps)]
	if sun := luminance(p.Sun.Color); sun > 0 && finite(sun) && p.Sun.Direction != (mgl32.Vec3{}) {
		c.lamps = append(c.lamps, causticLamp{-1, 0})
	}
	return len(c.lamps) > 0
}

func luminance(c mgl32.Vec3) float32 { return .2126*c[0] + .7152*c[1] + .0722*c[2] }

// causticWorth is about how brightly a point or spot light shines on a
// sphere, zero if it cannot reach it.
func causticWorth(l *gfx.Light, sphere mgl32.Vec4) float32 {
	to := sphere.Vec3().Sub(l.Position)
	away, radius := to.Len(), sphere[3]
	if away-radius >= l.Range {
		return 0
	}
	if l.Type == gfx.LightSpot && away > radius {
		off := math.Acos(float64(max(-1, min(1, to.Dot(l.Direction.Normalize())/away))))
		if off > float64(l.Outer)+math.Asin(float64(radius/away)) {
			return 0
		}
	}
	return max(0, luminance(l.Color)*l.Intensity) / max(away*away, radius*radius, .01)
}

// encodePairs shares the budget out and notes what moved.
func (g *causticTargets) encodePairs(r *Renderer, p *gfx.FramePacket, eye mgl32.Vec3) {
	c := &r.caustics
	g.head = slices.Grow(g.head[:0], causticPhotonsAt*4)[:causticPhotonsAt*4]
	clear(g.head)
	worth := func(l causticLamp, o causticCaster) float32 {
		if l.index < 0 {
			return luminance(p.Sun.Color) * o.worth
		}
		return causticWorth(&p.Lights[l.index], o.sphere) * o.worth
	}
	total, n := float32(0), 0
	for _, l := range c.lamps {
		for _, o := range c.casters {
			if w := worth(l, o); w > 0 {
				total += w
				n++
			}
		}
	}
	// Every pair has a workgroup. The rest of them goes by worth.
	free := max(0, int(g.budget/causticGroup)-n)
	g.pairs, g.photons = 0, 0
	g.seen = g.seen[:0]
	for _, l := range c.lamps {
		if l.index < 0 {
			g.sun = true
			g.seen = appendFloats(g.seen, p.Sun.Direction[:]...)
			g.seen = appendFloats(g.seen, p.Sun.Color[:]...)
		} else {
			g.lamps = append(g.lamps, uint32(l.index))
			g.seen = append(g.seen, r.path.lights.records[l.index*gpuLightSize:(l.index+1)*gpuLightSize]...)
		}
		for _, o := range c.casters {
			w := worth(l, o)
			if !(w > 0) || uint32(g.pairs+1)*causticGroup > g.budget {
				continue
			}
			count := uint32(1+int(float64(free)*float64(w/total))) * causticGroup
			count = min(count, g.budget-g.photons)
			if count == 0 {
				continue
			}
			at := g.head[(causticPairsAt+g.pairs*causticPairWords)*4:]
			for j, x := range []uint32{g.photons, count, uint32(l.index), o.slot} {
				putU32(at[j*4:], x)
			}
			putFloats(at[16:], o.sphere[:])
			g.pairs++
			g.photons += count
		}
	}
	for _, o := range c.casters {
		if o.glass {
			g.casters = append(g.casters, o.slot)
		}
		in := &r.rt.inst[o.slot]
		for _, row := range [...]mgl32.Vec4{in.Inv0, in.Inv1, in.Inv2} {
			g.seen = appendFloats(g.seen, row[:]...)
		}
	}
	if bytes.Equal(g.seen, g.scene) {
		g.still++
	} else {
		g.still = 0
		g.scene = append(g.scene[:0], g.seen...)
	}
}

func appendFloats(dst []byte, v ...float32) []byte {
	n := len(dst)
	dst = append(dst, make([]byte, 4*len(v))...)
	putFloats(dst[n:], v)
	return dst
}

func (r *Renderer) causticTargets(t *viewTargets, label string) error {
	g := &t.caustics
	var err error
	if g.buf == 0 {
		if g.buf, err = r.dev.CreateBuffer(&gfx.BufferDesc{Label: label + ".caustics", Size: causticBytes(t.bw, t.bh, g.budget),
			Usage: gfx.BufferStorage | gfx.BufferCopyDst, Tag: gfx.MemRenderTarget}); err != nil {
			return err
		}
		if g.splats, err = r.dev.CreateTexture(&gfx.TextureDesc{Label: label + ".caustic_splats", Width: t.bw, Height: t.bh,
			Format: hdrFormat, Usage: gfx.TextureRenderTarget | gfx.TextureSampled, Tag: gfx.MemRenderTarget}); err != nil {
			return err
		}
		b := causticsComputeBindings{CausticData: g.buf, CausticSplats: g.splats, CausticScene: t.depth}
		if g.filter, err = r.dev.CreateBindGroup(&gfx.BindGroupDesc{Label: label + ".caustics_filter", Layout: r.lay.caustics, Entries: b.entries()}); err != nil {
			return err
		}
	}
	// Traced lighting draws the same surface buffer.
	surface := t.path.surface
	if t.path.mode == gfx.TracedLightOff {
		if g.own == 0 {
			if g.own, err = r.dev.CreateTexture(&gfx.TextureDesc{Label: label + ".caustic_surface", Width: t.bw, Height: t.bh,
				Format: hdrFormat, Usage: gfx.TextureRenderTarget | gfx.TextureSampled, Tag: gfx.MemRenderTarget}); err != nil {
				return err
			}
		}
		surface = g.own
	} else if g.own != 0 {
		r.Defer(g.own.Resource())
		g.own = 0
	}
	if g.draw != 0 && g.surface == surface {
		return nil
	}
	r.Defer(g.draw.Resource())
	g.surface = surface
	b := causticsPassBindings{CausticMemory: g.buf, CausticSurface: surface, CausticDepth: t.depth}
	g.draw, err = r.dev.CreateBindGroup(&gfx.BindGroupDesc{Label: label + ".caustics", Layout: r.lay.causticsDraw, Entries: b.entries()})
	return err
}

func (g *causticTargets) free(r *Renderer) {
	for _, id := range []gfx.BindGroupID{g.draw, g.filter, g.trace[0].id, g.trace[1].id} {
		r.Defer(id.Resource())
	}
	r.Defer(g.buf.Resource())
	r.Defer(g.splats.Resource())
	r.Defer(g.own.Resource())
	*g = causticTargets{}
}

// upload writes the header for this frame, whose uniform is filled.
func (g *causticTargets) upload(r *Renderer, t *viewTargets, v *gfx.View) error {
	if !g.on {
		return nil
	}
	frame := r.stats.Frames + 1
	g.next = pixelGICamera{frame: frame, viewProj: r.steadyViewProj(), view: r.frame.View, origin: v.Lens.Origin, w: t.w, h: t.h}
	last, b := &g.last, g.head
	kept := uint32(0)
	if last.frame != 0 && last.frame+1 == frame && !v.Lens.Cut {
		kept = 1
		o := v.Lens.Origin
		shift := mgl32.Translate3D(float32(o[0]-last.origin[0]), float32(o[1]-last.origin[1]), float32(o[2]-last.origin[2]))
		clip, view := r.jittered(last.viewProj).Mul4(shift), last.view.Mul4(shift)
		for i := range 4 {
			row := clip.Row(i)
			putFloats(b[(16+4*i)*4:], row[:])
		}
		row := view.Row(2)
		putFloats(b[32*4:], row[:])
	} else {
		g.still = 0
	}
	g.flip = 1 - g.flip
	limit := float32(causticMoving)
	if g.still > 0 {
		limit = causticStill
	}
	// Discs shrink while nothing moves: many frames then fill the gaps
	// between photons (Hachisuka et al. 2008, Progressive Photon Mapping).
	scale := float32(max(.4, math.Pow(1+float64(g.still)/4, -1./6)))
	split := uint32(0)
	if g.split {
		split = 1
	}
	for i, x := range []uint32{t.w, t.h, last.w, last.h, uint32(frame), kept, g.flip, g.photons, uint32(g.pairs),
		causticPhotonsAt + g.budget*causticPhotonWords, t.bw, math.Float32bits(limit), math.Float32bits(scale),
		math.Float32bits(g.strength), split, t.bw * t.bh} {
		putU32(b[i*4:], x)
	}
	return r.dev.WriteBuffer(g.buf, 0, b)
}

func (g *causticTargets) finish(frame uint64, complete bool) {
	if g.on && complete && g.next.frame == frame {
		g.last = g.next
	} else {
		g.last = pixelGICamera{}
	}
}

// causticFrames is how many frames a still view goes on changing.
func (r *Renderer) causticFrames(i int) int {
	if !r.CausticsActive(i) {
		return 1
	}
	return 1 + causticStill
}

// causticPass traces the photons, draws them and accumulates the picture.
type causticPass struct{ r *Renderer }

func (causticPass) Name() string     { return "caustics" }
func (causticPass) OwnTargets() bool { return true }

func (p causticPass) Encode(ctx *gfx.PassContext) error {
	r, t := p.r, p.r.cur
	g := &t.caustics
	if !g.on {
		return nil
	}
	if g.own != 0 {
		if err := r.drawSurfaceBuffer(ctx, t, g.own); err != nil {
			return err
		}
	}
	splat, ok, failed := r.ready(causticSplatKey())
	if failed {
		return errBuiltinFailed
	}
	if !ok {
		return nil
	}
	group, err := r.traceGroup(t, &g.trace, g.surface, g.buf)
	if err != nil {
		return fmt.Errorf("render: caustics: %w", err)
	}
	c := ctx.Cmds
	pipe := r.caustics.trace[0]
	if r.rt.native.active {
		pipe = r.caustics.trace[1]
	}
	c.BeginCompute()
	c.SetPipeline(pipe)
	c.SetBindGroup(0, ctx.FrameGroup)
	c.SetBindGroup(1, group)
	if r.rt.native.active {
		c.SetBindGroup(2, r.rt.native.group)
	}
	c.Dispatch(g.photons/causticGroup, 1, 1)
	c.EndPass()

	c.BeginPass(gfx.RenderPassDesc{Label: "caustics.splat", Color: gfx.ColorAttachment{Target: g.splats}, Width: t.w, Height: t.h})
	c.SetPipeline(splat)
	c.SetBindGroup(0, ctx.FrameGroup)
	c.SetBindGroup(1, g.draw)
	c.Draw(4, g.photons, 0, 0)
	c.EndPass()

	c.BeginCompute()
	c.SetPipeline(r.caustics.filter)
	c.SetBindGroup(0, ctx.FrameGroup)
	c.SetBindGroup(1, g.filter)
	c.Dispatch((t.w+7)/8, (t.h+7)/8, 1)
	c.EndPass()
	return nil
}

// causticAddPass adds the light to the opaque picture, below decals, sky
// and fog.
type causticAddPass struct{ r *Renderer }

func (causticAddPass) Name() string     { return "caustics-add" }
func (causticAddPass) OwnTargets() bool { return true }

func (p causticAddPass) Encode(ctx *gfx.PassContext) error {
	r, t := p.r, p.r.cur
	if !t.caustics.on {
		return nil
	}
	pipe, ok, failed := r.ready(causticKey())
	if failed {
		return errBuiltinFailed
	}
	if !ok {
		return nil
	}
	c := ctx.Cmds
	c.BeginPass(r.colorPass(ctx, "caustics.add"))
	c.SetPipeline(pipe)
	c.SetBindGroup(0, ctx.FrameGroup)
	c.SetBindGroup(1, t.caustics.draw)
	c.Draw(3, 1, 0, 0)
	c.EndPass()
	return nil
}
