package scene2d

import (
	_ "embed"
	"encoding/binary"
	"errors"
	"image"
	"image/color"
	"math"
	"slices"

	"github.com/trogonengine/core/contracts/gfx"
)

// ShaderName is the overlay's shader program.
const ShaderName = "trogon.scene2d"

//go:embed scene2d.wgsl
var quadWGSL string

//go:embed light2d.wgsl
var lightWGSL string

//go:embed particle2d.wgsl
var particleWGSL string

// quadStride is one instance: a clip-space rectangle, an sRGB colour, the
// rectangle in pixels and its relief.
const quadStride = 96

// Quad is a filled rectangle in a view's pixels, origin at the top left.
// Its colour is sRGB, as an image stores it. Light, Height, Bevel and Shine
// are the [Sprite]'s, with lengths in pixels.
type Quad struct {
	Art                         Art
	Rect                        image.Rectangle
	Color                       color.NRGBA
	Layer                       int32
	Light, Height, Bevel, Shine float32
}

// Pass draws quads over every view after tone mapping, at
// [gfx.PassOverlay]. The quads are not tone mapped or depth tested, and
// without a Light an opaque quad's pixels are exactly its colour, so a 2D
// scene drawn with it can be hit-tested pixel for pixel. Later quads cover
// earlier ones. [Pass.Show] adds light and particle effects.
type Pass struct {
	r       gfx.Renderer
	quads   []Quad
	buf     buffer
	data    []byte
	outputs []gfx.TextureFormat // prewarmed

	layout        gfx.BindGroupLayoutID
	group         gfx.BindGroupID
	uniform       gfx.BufferID
	light         [lightSize]byte
	records       []byte
	lightItems    []lightItem
	lightCapacity int

	// The particles' textures (group 1 of particle2d.wgsl): the white
	// texel for looks without one, and a group per texture drawn, kept
	// while the shown effects use it.
	looks    gfx.BindGroupLayoutID
	white    gfx.TextureID
	sampler  gfx.SamplerID
	plain    gfx.BindGroupID
	textures map[gfx.TextureID]lookTexture
	// The textures and atlases of the shown looks, 0 none, shared by the
	// looks that agree, and each look's of the effect being placed.
	extras     []lookExtra
	lookExtras []uint32

	particles []particle
	partBuf   buffer
	runs      []run
	shaders   map[gfx.ParticleShader]shader

	// Tile maps: the draws of the shown maps' layers, each map's tiles,
	// the tilesets' groups with the nearest sampler, and the instances
	// written in this frame.
	draws        []tileDraw
	tileCaches   map[tileKey]*tileCache
	tileGroups   map[gfx.TextureID]lookTexture
	nearest      gfx.SamplerID
	tileBuf      buffer
	tileAt       int
	edgeX, edgeY []float32
	tileBuilds   int // tile caches built, for tests
}

// buffer is a vertex buffer that grows.
type buffer struct {
	label  string
	id     gfx.BufferID
	stride int
	cap    int // instances it holds
}

// Register adds the overlay shader and pass to r. Call it once, outside a
// frame.
func Register(r gfx.Renderer) (*Pass, error) {
	dev := r.Device()
	p := &Pass{r: r, buf: buffer{label: "scene2d.quads", stride: quadStride},
		partBuf: buffer{label: "scene2d.particles", stride: particleStride}, shaders: make(map[gfx.ParticleShader]shader),
		tileBuf: buffer{label: "scene2d.tiles", stride: tileStride}}
	var err error
	if p.layout, err = dev.CreateBindGroupLayout(&gfx.BindGroupLayoutDesc{Label: "scene2d", Entries: []gfx.BindingLayout{
		{Binding: 0, Visibility: gfx.StageFragment, Type: gfx.BindingReadOnlyStorageBuffer}}}); err != nil {
		return nil, err
	}
	if p.uniform, err = dev.CreateBuffer(&gfx.BufferDesc{Label: "scene2d.light", Size: lightSize + 32,
		Usage: gfx.BufferStorage | gfx.BufferCopyDst}); err != nil {
		p.Close()
		return nil, err
	}
	if p.group, err = dev.CreateBindGroup(&gfx.BindGroupDesc{Label: "scene2d", Layout: p.layout,
		Entries: []gfx.BindGroupEntry{{Binding: 0, Buffer: p.uniform}}}); err != nil {
		p.Close()
		return nil, err
	}
	if err = p.createLooks(dev); err != nil {
		p.Close()
		return nil, err
	}
	err = r.RegisterShader(&gfx.ShaderProgram{
		Name: ShaderName, WGSL: lightWGSL + quadWGSL, Features: []string{"LINEAR_OUT"},
		VertexEntry: "vs_main", FragmentEntry: "fs_main", BindGroupLayouts: []gfx.BindGroupLayoutID{p.layout, p.looks, p.looks},
		VertexLayouts: [][]gfx.VertexBufferLayout{{{Stride: quadStride, Instance: true, Attributes: []gfx.VertexAttribute{
			{Format: gfx.VertexFloat32x4, Location: 0},
			{Format: gfx.VertexFloat32x4, Offset: 16, Location: 1},
			{Format: gfx.VertexFloat32x4, Offset: 32, Location: 2},
			{Format: gfx.VertexFloat32x4, Offset: 48, Location: 3},
			{Format: gfx.VertexFloat32x4, Offset: 64, Location: 4},
			{Format: gfx.VertexFloat32x4, Offset: 80, Location: 5},
		}}}},
	})
	if err == nil {
		err = p.registerTiles()
	}
	if err == nil {
		err = p.register("", disc)
	}
	if err == nil {
		err = r.RegisterPass(gfx.PassOverlay, p)
	}
	if err != nil {
		p.Close()
		return nil, err
	}
	return p, nil
}

// Key is the pipeline the pass uses on an output of format out.
func Key(out gfx.TextureFormat) gfx.PipelineKey {
	var f uint32
	if out.IsSRGB() {
		f = 1 // LINEAR_OUT: the output encodes sRGB itself
	}
	return gfx.PipelineKey{Shader: ShaderName, Features: f, Topology: gfx.TriangleList, Cull: gfx.CullNone,
		Blend: gfx.BlendAlpha, ColorFormat: out}
}

// Prewarm builds the pass's pipelines for the given output formats, now and
// for every particle shader added later.
func (p *Pass) Prewarm(outputs ...gfx.TextureFormat) error {
	var keys []gfx.PipelineKey
	for _, f := range outputs {
		if !slices.Contains(p.outputs, f) {
			p.outputs = append(p.outputs, f)
		}
		keys = append(keys, Key(f), tileKeyOf(f))
		for _, s := range p.shaders {
			keys = append(keys, s.keys(f)...)
		}
	}
	return p.r.Pipelines().Prewarm(keys...)
}

// Set replaces the quads drawn from the next frame on. The pass keeps its
// own copy. It clears the light, the particles and the tile maps of
// [Pass.Show].
func (p *Pass) Set(quads []Quad) {
	p.quads, p.particles, p.draws = append(p.quads[:0], quads...), p.particles[:0], p.draws[:0]
	clear(p.tileCaches)
	p.light = [lightSize]byte{}
	p.records = p.records[:0]
	p.order(nil)
	p.dropTextures()
}

// Close releases the pass's resources after the frames that use them.
func (p *Pass) Close() {
	for _, b := range []*buffer{&p.buf, &p.partBuf, &p.tileBuf} {
		if b.id != 0 {
			p.r.Defer(b.id.Resource())
			b.id, b.cap = 0, 0
		}
	}
	p.freeLooks()
	clear(p.tileCaches)
	p.draws = p.draws[:0]
	if p.group != 0 {
		p.r.Defer(p.group.Resource())
	}
	if p.uniform != 0 {
		p.r.Defer(p.uniform.Resource())
	}
	if p.layout != 0 {
		p.r.Defer(p.layout.Resource())
	}
	p.group, p.uniform, p.layout = 0, 0, 0
}

// Name implements [gfx.Pass].
func (*Pass) Name() string { return "scene2d" }

// OwnTargets implements [gfx.TargetPass]: the overlay draws colour alone.
func (*Pass) OwnTargets() bool { return true }

// Encode implements [gfx.Pass]. Each view gets its own part of the buffer,
// so the views of one frame do not overwrite each other's quads.
func (p *Pass) Encode(ctx *gfx.PassContext) error {
	if len(p.quads)+len(p.particles)+len(p.draws) == 0 || ctx.Width == 0 || ctx.Height == 0 {
		return nil
	}
	if p.group == 0 {
		return gfx.ErrClosed
	}
	if ctx.ViewIndex == 0 {
		views := len(ctx.Packet.Views)
		if err := p.grow(&p.buf, len(p.quads)*views); err != nil {
			return err
		}
		if err := p.grow(&p.partBuf, len(p.particles)*views); err != nil {
			return err
		}
		if err := p.uploadLights(); err != nil {
			return err
		}
		p.tileAt = 0
	}
	if (ctx.ViewIndex+1)*len(p.quads) > p.buf.cap || (ctx.ViewIndex+1)*len(p.particles) > p.partBuf.cap {
		return errors.New("scene2d: the scene changed inside a frame")
	}
	w, h := float32(ctx.Width), float32(ctx.Height)
	p.data = p.data[:0]
	for _, q := range p.quads {
		r := q.Rect
		c := q.Color
		u, v, du, dv := q.Art.region()
		sn, cs := math.Sincos(float64(q.Art.Angle))
		normal := float32(0)
		if q.Art.Normal != 0 && p.live(q.Art.Normal) {
			normal = 1
		}
		if c == (color.NRGBA{}) && q.Art.Texture != 0 {
			c = color.NRGBA{255, 255, 255, 255}
		}
		p.data = appendFloats(p.data,
			2*float32(r.Min.X)/w-1, 1-2*float32(r.Min.Y)/h, 2*float32(r.Max.X)/w-1, 1-2*float32(r.Max.Y)/h,
			float32(c.R)/255, float32(c.G)/255, float32(c.B)/255, float32(c.A)/255,
			float32(r.Min.X), float32(r.Min.Y), float32(r.Max.X), float32(r.Max.Y),
			q.Light, q.Bevel, q.Height, q.Shine, u, v, du, dv, float32(cs), float32(sn), w/h, normal)
	}
	quads, err := p.write(&p.buf, ctx.ViewIndex*len(p.quads))
	if err != nil {
		return err
	}
	p.data = p.data[:0]
	for i := range p.particles {
		p.data = p.particles[i].append(p.data, w, h, &p.extras[p.particles[i].look.extra])
	}
	particles, err := p.write(&p.partBuf, ctx.ViewIndex*len(p.particles))
	if err != nil {
		return err
	}
	tiles, err := p.writeTiles(w, h)
	if err != nil {
		return err
	}
	c := ctx.Cmds
	c.BeginPass(gfx.RenderPassDesc{Label: "scene2d", Color: gfx.ColorAttachment{Target: ctx.Color, Load: ctx.ColorLoad, Clear: ctx.ClearColor},
		Width: ctx.Width, Height: ctx.Height})
	defer c.EndPass()
	ctx.ColorLoad = gfx.LoadKeep
	c.SetBindGroup(0, p.group)
	for _, run := range p.runs {
		if run.tiles {
			d := &p.draws[run.first]
			if d.count == 0 || !p.live(d.texture) {
				continue
			}
			pipe, err := ctx.Pipelines.Get(tileKeyOf(ctx.ColorFormat))
			if err != nil {
				return err
			}
			c.SetPipeline(pipe)
			c.SetBindGroup(1, d.group)
			c.SetVertexBuffer(0, p.tileBuf.id, tiles+uint64(d.first)*tileStride)
			c.Draw(6, uint32(d.count), 0, 0)
			continue
		}
		key, buf, at := Key(ctx.ColorFormat), p.buf.id, quads+uint64(run.first)*quadStride
		if run.particles {
			key, buf, at = particleKey(run.look, ctx.ColorFormat), p.partBuf.id, particles+uint64(run.first)*particleStride
		}
		pipe, err := ctx.Pipelines.Get(key)
		if err != nil {
			return err
		}
		c.SetPipeline(pipe)
		if run.particles {
			// A texture destroyed since Show draws as the white texel.
			group := p.plain
			if x := &p.extras[run.look.extra]; x.group != 0 && p.live(x.texture) {
				group = x.group
			}
			c.SetBindGroup(1, group)
		} else {
			a := p.quads[run.first].Art
			for i, id := range [...]gfx.TextureID{a.Texture, a.Normal} {
				group := p.plain
				if entry := p.textures[id]; entry.group != 0 && p.live(id) {
					group = entry.group
				}
				c.SetBindGroup(uint32(i+1), group)
			}
		}
		c.SetVertexBuffer(0, buf, at)
		c.Draw(6, uint32(run.count), 0, 0)
	}
	return nil
}

// writeTiles uploads the tiles a w by h view shows after those of the
// frame's earlier views, and returns their offset. The views of a frame
// cull differently, so the buffer fills as they come; when it is full, a
// larger one takes over and the old one stays until its frames are done.
func (p *Pass) writeTiles(w, h float32) (uint64, error) {
	p.tileInstances(w, h)
	n := len(p.data) / tileStride
	if n == 0 {
		return 0, nil
	}
	if p.tileAt+n > p.tileBuf.cap {
		if err := p.replace(&p.tileBuf, max(p.tileAt+n, 2*p.tileBuf.cap, 64)); err != nil {
			return 0, err
		}
		p.tileAt = 0
	}
	at, err := p.write(&p.tileBuf, p.tileAt)
	p.tileAt += n
	return at, err
}

// write uploads p.data at instance first of b and returns its offset.
func (p *Pass) write(b *buffer, first int) (uint64, error) {
	at := uint64(first * b.stride)
	if len(p.data) == 0 {
		return at, nil
	}
	return at, p.r.Device().WriteBuffer(b.id, at, p.data)
}

// grow makes the buffer hold at least n instances.
func (p *Pass) grow(b *buffer, n int) error {
	if n <= b.cap {
		return nil
	}
	return p.replace(b, max(n, 2*b.cap, 64))
}

// replace gives b a new buffer of size instances.
func (p *Pass) replace(b *buffer, size int) error {
	id, err := p.r.Device().CreateBuffer(&gfx.BufferDesc{Label: b.label, Size: uint64(size * b.stride),
		Usage: gfx.BufferVertex | gfx.BufferCopyDst, Tag: gfx.MemInstance})
	if err != nil {
		return err
	}
	if b.id != 0 {
		p.r.Defer(b.id.Resource())
	}
	b.id, b.cap = id, size
	return nil
}

func appendFloats(b []byte, f ...float32) []byte {
	for _, v := range f {
		b = binary.LittleEndian.AppendUint32(b, math.Float32bits(v))
	}
	return b
}

// Grow on demand. Leave the last complete group alive if the device refuses
// the requested storage size. One dummy record satisfies runtime-array minima.
func (p *Pass) uploadLights() error {
	dev := p.r.Device()
	n := len(p.records)
	if n > max(32, p.lightCapacity) {
		limit := dev.Caps().Limits.MaxStorageBufferBindingSize
		if limit != 0 && uint64(n+lightSize) > limit {
			return errors.New("scene2d: lighting exceeds device storage limit")
		}
		capacity := max(n, p.lightCapacity*2)
		if uint64(capacity+lightSize) > limit {
			capacity = n
		}
		id, err := dev.CreateBuffer(&gfx.BufferDesc{Label: "scene2d.light", Size: uint64(capacity + lightSize), Usage: gfx.BufferStorage | gfx.BufferCopyDst})
		if err != nil {
			return err
		}
		group, err := dev.CreateBindGroup(&gfx.BindGroupDesc{Label: "scene2d", Layout: p.layout, Entries: []gfx.BindGroupEntry{{Binding: 0, Buffer: id}}})
		if err != nil {
			p.r.Defer(id.Resource())
			return err
		}
		p.r.Defer(p.group.Resource())
		p.r.Defer(p.uniform.Resource())
		p.group, p.uniform, p.lightCapacity = group, id, capacity
	}
	if err := dev.WriteBuffer(p.uniform, 0, p.light[:]); err != nil {
		return err
	}
	if n > 0 {
		return dev.WriteBuffer(p.uniform, lightSize, p.records)
	}
	return nil
}
