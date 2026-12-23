package scene2d

import (
	"math"

	"github.com/trogonengine/core/contracts/gfx"
)

// lookTexture is the group of a texture the particles draw with.
type lookTexture struct {
	group  gfx.BindGroupID // 0: none
	failed bool            // the texture could not be bound
	used   bool            // by the effects of the last Show
}

// textures is what a renderer that knows its textures tells: the
// [render.Renderer] does.
type textures interface {
	HasTexture(gfx.TextureID) bool
}

// live reports whether a texture is still there: one the renderer
// destroyed draws as none.
func (p *Pass) live(t gfx.TextureID) bool {
	if r, ok := p.r.(textures); ok {
		return r.HasTexture(t)
	}
	return p.r.Device().Bytes(t.Resource()) > 0
}

// createLooks makes the particles' texture layout, the white texel and the
// sampler.
func (p *Pass) createLooks(dev gfx.Device) error {
	var err error
	vis := gfx.StageVertex | gfx.StageFragment
	if p.looks, err = dev.CreateBindGroupLayout(&gfx.BindGroupLayoutDesc{Label: "scene2d.looks", Entries: []gfx.BindingLayout{
		{Binding: 0, Visibility: vis, Type: gfx.BindingTexture, Sample: gfx.SampleFloat, View: gfx.TextureDim2D},
		{Binding: 1, Visibility: vis, Type: gfx.BindingSampler},
	}}); err != nil {
		return err
	}
	if p.white, err = dev.CreateTexture(&gfx.TextureDesc{Label: "scene2d.white", Width: 1, Height: 1, Format: gfx.FormatRGBA8Unorm,
		Usage: gfx.TextureSampled | gfx.TextureCopyDst, Tag: gfx.MemTexture}); err != nil {
		return err
	}
	if err = dev.WriteTexture(p.white, 0, 0, []byte{255, 255, 255, 255}); err != nil {
		return err
	}
	if p.sampler, err = dev.CreateSampler(&gfx.SamplerDesc{Label: "scene2d.looks", Filter: gfx.FilterLinear,
		MipFilter: gfx.FilterLinear, Address: gfx.AddressClamp}); err != nil {
		return err
	}
	// Tiles take the nearest texel, so that pixel art stays sharp and
	// tiles that touch in the tileset do not bleed.
	if p.nearest, err = dev.CreateSampler(&gfx.SamplerDesc{Label: "scene2d.tiles", Filter: gfx.FilterNearest,
		MipFilter: gfx.FilterNearest, Address: gfx.AddressClamp}); err != nil {
		return err
	}
	p.plain, err = p.bind(dev, p.white, p.sampler)
	return err
}

func (p *Pass) bind(dev gfx.Device, t gfx.TextureID, s gfx.SamplerID) (gfx.BindGroupID, error) {
	return dev.CreateBindGroup(&gfx.BindGroupDesc{Label: "scene2d.look", Layout: p.looks, Entries: []gfx.BindGroupEntry{
		{Binding: 0, Texture: t}, {Binding: 1, Sampler: s}}})
}

// texture returns the group of a look's texture, 0 for none or one the
// renderer does not know.
func (p *Pass) texture(t gfx.TextureID) gfx.BindGroupID {
	return p.groupIn(&p.textures, p.sampler, t)
}

// groupIn returns the group of texture t with sampler s, kept in groups
// while the shown scene uses it, or 0 for none or one the renderer does
// not know.
func (p *Pass) groupIn(groups *map[gfx.TextureID]lookTexture, s gfx.SamplerID, t gfx.TextureID) gfx.BindGroupID {
	if t == 0 || p.looks == 0 {
		return 0
	}
	e, ok := (*groups)[t]
	if ok && e.used {
		return e.group
	}
	// Its first use in this Show.
	if !p.live(t) {
		if e.group != 0 {
			p.r.Defer(e.group.Resource())
		}
		e = lookTexture{}
	} else if e.group == 0 && !e.failed {
		var err error
		e.group, err = p.bind(p.r.Device(), t, s)
		e.failed = err != nil
	}
	e.used = true
	if *groups == nil {
		*groups = make(map[gfx.TextureID]lookTexture)
	}
	(*groups)[t] = e
	return e.group
}

// dropTextures lets go of the groups of the textures the last Show did not
// draw, so that a destroyed texture is not held.
func (p *Pass) dropTextures() { p.dropIn(p.textures) }

func (p *Pass) dropIn(groups map[gfx.TextureID]lookTexture) {
	for t, e := range groups {
		if !e.used {
			if e.group != 0 {
				p.r.Defer(e.group.Resource())
			}
			delete(groups, t)
			continue
		}
		e.used = false
		groups[t] = e
	}
}

// releaseTextures lets go of every texture's group.
func (p *Pass) releaseTextures() {
	for _, groups := range []map[gfx.TextureID]lookTexture{p.textures, p.tileGroups} {
		for t, e := range groups {
			if e.group != 0 {
				p.r.Defer(e.group.Resource())
			}
			delete(groups, t)
		}
	}
}

func (p *Pass) freeLooks() {
	p.releaseTextures()
	if p.plain != 0 {
		p.r.Defer(p.plain.Resource())
	}
	if p.white != 0 {
		p.r.Defer(p.white.Resource())
	}
	if p.sampler != 0 {
		p.r.Defer(p.sampler.Resource())
	}
	if p.nearest != 0 {
		p.r.Defer(p.nearest.Resource())
	}
	if p.looks != 0 {
		p.r.Defer(p.looks.Resource())
	}
	p.plain, p.white, p.sampler, p.nearest, p.looks = 0, 0, 0, 0, 0
}

// lookExtra is what a look draws with besides its shader: its texture and
// what particle_atlas.wgsl's particle_frames takes of it.
type lookExtra struct {
	texture gfx.TextureID
	group   gfx.BindGroupID // the texture's; 0: none, the white texel
	grid    [4]float32
	flags   float32
}

// extra returns the index in p.extras of a look's texture and atlas,
// adding them the first time.
func (p *Pass) extra(g *gfx.ParticleLook) uint32 {
	x := lookExtra{group: p.texture(g.Texture)}
	if x.group != 0 {
		x.texture = g.Texture
	}
	x.grid, x.flags = atlas(g, x.group != 0)
	for i := range p.extras {
		if p.extras[i] == x {
			return uint32(i)
		}
	}
	p.extras = append(p.extras, x)
	return uint32(len(p.extras) - 1)
}

// atlas returns what particle_atlas.wgsl's particle_frames takes of a
// look, as the 3D renderer passes it: columns, rows, frames and frames per
// second, and the flags (1 loop, 2 blend, 4 random, 8 textured).
func atlas(g *gfx.ParticleLook, textured bool) (grid [4]float32, flags float32) {
	cols, rows := max(float32(g.Atlas[0]), 1), max(float32(g.Atlas[1]), 1)
	frames := cols * rows
	if g.Flipbook.Frames > 0 {
		frames = min(frames, float32(g.Flipbook.Frames))
	}
	rate := g.Flipbook.Rate
	if !(rate > 0) || math.IsInf(float64(rate), 0) {
		rate = 0
	}
	var f uint32
	if g.Flipbook.Loop {
		f |= 1
	}
	if g.Flipbook.Blend {
		f |= 2
	}
	if g.Flipbook.Random {
		f |= 4
	}
	if textured {
		f |= 8
	}
	return [4]float32{cols, rows, frames, rate}, float32(f)
}
