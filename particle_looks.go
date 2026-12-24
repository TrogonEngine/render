package render

import (
	"bytes"
	"math"

	"github.com/trogonengine/core/contracts/gfx"
	"github.com/trogonengine/core/contracts/gfx/ibl"
)

// particleDepthShader copies the opaque scene's view distance for soft
// particles.
const particleDepthShader = "god3.particle-depth"

// passParticleDepth runs after the opaque scene, its decals, sky and fog,
// before the transparent passes.
const passParticleDepth gfx.PassOrder = 290

// lookFloats is what particle_scene.wgsl holds per look: two vec4s.
const lookFloats = 8

// particleLooks is the frame's state of the particle looks that need more
// than the instance record: a texture, an atlas, a flipbook or soft edges.
// Frames without any keep the buffers as they are and draw with the
// shared white texture and the far scene distance.
type particleLooks struct {
	slots []uint32 // per packet look: its record in data plus one, or 0
	data  []byte   // records of particle_scene.wgsl's particle_looks
	sent  []byte   // what the buffer holds
	soft  []bool   // per view: a soft particle is drawn

	buf      gfx.BufferID
	capacity int    // bytes of buf
	gen      uint32 // bumped when buf is replaced
	far      gfx.TextureID
	farGroup gfx.BindGroupID // far and buf
	white    gfx.BindGroupID // the white texel, for looks without a texture

	groups map[gfx.TextureID]gfx.BindGroupID // by texture, made when first drawn
}

func (l *particleLooks) create(r *Renderer) error {
	dev := r.dev
	var err error
	if l.far, err = dev.CreateTexture(&gfx.TextureDesc{Label: "particles.far", Width: 1, Height: 1, Format: hdrFormat,
		Usage: gfx.TextureSampled | gfx.TextureCopyDst, Tag: gfx.MemTexture}); err != nil {
		return err
	}
	var far [8]byte
	for i := range 4 {
		ibl.PutF16(far[i*2:], 65504)
	}
	if err = dev.WriteTexture(l.far, 0, 0, far[:]); err != nil {
		return err
	}
	lb := particleLookBindings{LookTexture: r.shared.white, LookSampler: r.shared.clampSampler}
	if l.white, err = dev.CreateBindGroup(&gfx.BindGroupDesc{Label: "particles.white", Layout: r.lay.particleLook, Entries: lb.entries()}); err != nil {
		return err
	}
	return l.grow(r, lookFloats*4)
}

// grow replaces the buffer by one of at least n bytes.
func (l *particleLooks) grow(r *Renderer, n int) error {
	size := max(l.capacity*2, n, lookFloats*4*16)
	buf, err := r.dev.CreateBuffer(&gfx.BufferDesc{Label: "particles.looks", Size: uint64(size),
		Usage: gfx.BufferStorage | gfx.BufferCopyDst, Tag: gfx.MemUniform})
	if err != nil {
		return err
	}
	sb := particleSceneBindings{SceneDistance: l.far, ParticleLooks: buf}
	group, err := r.dev.CreateBindGroup(&gfx.BindGroupDesc{Label: "particles.far", Layout: r.lay.particleScene, Entries: sb.entries()})
	if err != nil {
		r.Defer(buf.Resource())
		return err
	}
	if l.buf != 0 {
		r.Defer(l.buf.Resource())
		r.Defer(l.farGroup.Resource())
	}
	l.buf, l.farGroup, l.capacity = buf, group, size
	l.sent = l.sent[:0]
	l.gen++
	return nil
}

func (l *particleLooks) free(r *Renderer) {
	for _, g := range l.groups {
		r.Defer(g.Resource())
	}
	for _, g := range []gfx.BindGroupID{l.white, l.farGroup} {
		if g != 0 {
			r.Defer(g.Resource())
		}
	}
	if l.buf != 0 {
		r.Defer(l.buf.Resource())
	}
	if l.far != 0 {
		r.Defer(l.far.Resource())
	}
	*l = particleLooks{}
}

// forget drops the group of a texture being destroyed.
func (l *particleLooks) forget(r *Renderer, t gfx.TextureID) {
	if g, ok := l.groups[t]; ok {
		r.Defer(g.Resource())
		delete(l.groups, t)
	}
}

// hasExtras reports whether a look needs its record.
func hasExtras(r *Renderer, l *gfx.ParticleLook) bool {
	if l.Soft > 0 || hasHeat(l) || l.Atlas[0] > 1 || l.Atlas[1] > 1 {
		return true
	}
	_, ok := r.textures[l.Texture]
	return ok && l.Texture != 0
}

// prepare gives each look of the packet that needs one its record, for
// the views about to be packed, and uploads the records that changed.
func (l *particleLooks) prepare(r *Renderer, p *gfx.FramePacket) {
	l.soft = l.soft[:0]
	for range p.Views {
		l.soft = append(l.soft, false)
	}
	l.slots = l.slots[:0]
	l.data = l.data[:0]
	if l.buf == 0 {
		return // no built-in passes
	}
	for i := range p.Looks {
		g := &p.Looks[i]
		if !hasExtras(r, g) {
			l.slots = append(l.slots, 0)
			continue
		}
		var rec [lookFloats * 4]byte
		cols, rows := max(float32(g.Atlas[0]), 1), max(float32(g.Atlas[1]), 1)
		frames := cols * rows
		if g.Flipbook.Frames > 0 {
			frames = min(frames, float32(g.Flipbook.Frames))
		}
		var flags uint32
		if g.Flipbook.Loop {
			flags |= 1
		}
		if g.Flipbook.Blend {
			flags |= 2
		}
		if g.Flipbook.Random {
			flags |= 4
		}
		if _, ok := r.textures[g.Texture]; ok && g.Texture != 0 {
			flags |= 8
		}
		rate := g.Flipbook.Rate
		if !(rate > 0) || math.IsInf(float64(rate), 0) {
			rate = 0
		}
		soft := g.Soft
		if !(soft > 0) || math.IsInf(float64(soft), 0) {
			soft = 0
		}
		var heat float32
		if hasHeat(g) {
			heat = g.Heat
		}
		putFloats(rec[:], []float32{cols, rows, frames, rate, float32(flags), soft, heat})
		l.data = append(l.data, rec[:]...)
		l.slots = append(l.slots, uint32(len(l.data)/len(rec)))
	}
	if len(l.data) == 0 || bytes.Equal(l.data, l.sent) {
		return
	}
	if len(l.data) > l.capacity {
		if err := l.grow(r, len(l.data)); err != nil {
			r.cfg.Logger.Warn("render: particle looks", "err", err)
			clear(l.slots)
			return
		}
	}
	if err := r.dev.WriteBuffer(l.buf, 0, l.data); err != nil {
		r.cfg.Logger.Warn("render: particle looks", "err", err)
		clear(l.slots)
		return
	}
	l.sent = append(l.sent[:0], l.data...)
}

// slot returns the record of a billboard's look plus one, or 0.
func (l *particleLooks) slot(look uint32) uint32 {
	if look == 0 || int(look) > len(l.slots) {
		return 0
	}
	return l.slots[look-1]
}

// texture returns the group of a look's texture, the white texel when it
// has none the renderer knows.
func (l *particleLooks) texture(r *Renderer, g *gfx.ParticleLook) gfx.BindGroupID {
	if g.Texture == 0 {
		return l.white
	}
	if group, ok := l.groups[g.Texture]; ok {
		return group
	}
	if _, ok := r.textures[g.Texture]; !ok || l.white == 0 {
		return l.white
	}
	lb := particleLookBindings{LookTexture: g.Texture, LookSampler: r.shared.clampSampler}
	group, err := r.dev.CreateBindGroup(&gfx.BindGroupDesc{Label: "particles.texture", Layout: r.lay.particleLook, Entries: lb.entries()})
	if err != nil {
		r.cfg.Logger.Warn("render: particle texture", "err", err)
		return l.white
	}
	if l.groups == nil {
		l.groups = make(map[gfx.TextureID]gfx.BindGroupID)
	}
	l.groups[g.Texture] = group
	return group
}

// sceneGroup returns the group 3 of a view's particles: its scene distance
// when this frame copied it, else the far one.
func (l *particleLooks) sceneGroup(t *viewTargets) gfx.BindGroupID {
	if t.softOK && t.softGen == l.gen {
		return t.softGroup
	}
	return l.farGroup
}

// particleDepthPass copies the view distance of the opaque scene for the
// soft particles of a view, when it has any.
type particleDepthPass struct{ r *Renderer }

func (particleDepthPass) Name() string     { return "particle-depth" }
func (particleDepthPass) OwnTargets() bool { return true }

func (p particleDepthPass) Encode(ctx *gfx.PassContext) error {
	r, t := p.r, p.r.cur
	l := &r.looks
	t.softOK = false
	if ctx.ViewIndex >= len(l.soft) || !l.soft[ctx.ViewIndex] {
		return nil
	}
	pipe, ok, failed := r.optional(fullscreenKey(particleDepthShader, 0, hdrFormat))
	if failed {
		return errBuiltinFailed
	}
	if !ok {
		return nil
	}
	if t.softDist == 0 {
		var err error
		if t.softDist, err = r.dev.CreateTexture(&gfx.TextureDesc{Label: "particles.distance", Width: t.bw, Height: t.bh, Format: hdrFormat,
			Usage: gfx.TextureRenderTarget | gfx.TextureSampled, Tag: gfx.MemRenderTarget}); err != nil {
			return err
		}
		t.softGen = 0
	}
	if t.softGen != l.gen || t.softGroup == 0 {
		if t.softGroup != 0 {
			r.Defer(t.softGroup.Resource())
			t.softGroup = 0
		}
		sb := particleSceneBindings{SceneDistance: t.softDist, ParticleLooks: l.buf}
		g, err := r.dev.CreateBindGroup(&gfx.BindGroupDesc{Label: "particles.scene", Layout: r.lay.particleScene, Entries: sb.entries()})
		if err != nil {
			return err
		}
		t.softGroup, t.softGen = g, l.gen
	}
	c := ctx.Cmds
	c.BeginPass(gfx.RenderPassDesc{Label: "particle-depth", Width: ctx.Width, Height: ctx.Height,
		Color: gfx.ColorAttachment{Target: t.softDist, Load: gfx.LoadClear}})
	c.SetPipeline(pipe)
	c.SetBindGroup(0, ctx.FrameGroup)
	c.SetBindGroup(1, t.aoGroup)
	c.Draw(3, 1, 0, 0)
	c.EndPass()
	t.softOK = true
	return nil
}
