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
const quadStride = 64

// Quad is a filled rectangle in a view's pixels, origin at the top left.
// Its colour is sRGB, as an image stores it. Light, Height, Bevel and Shine
// are the [Sprite]'s, with lengths in pixels.
type Quad struct {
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

	layout  gfx.BindGroupLayoutID
	group   gfx.BindGroupID
	uniform gfx.BufferID
	light   [lightSize]byte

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
		partBuf: buffer{label: "scene2d.particles", stride: particleStride}, shaders: make(map[gfx.ParticleShader]shader)}
	var err error
	if p.layout, err = dev.CreateBindGroupLayout(&gfx.BindGroupLayoutDesc{Label: "scene2d", Entries: []gfx.BindingLayout{
		{Binding: 0, Visibility: gfx.StageFragment, Type: gfx.BindingUniformBuffer}}}); err != nil {
		return nil, err
	}
	if p.uniform, err = dev.CreateBuffer(&gfx.BufferDesc{Label: "scene2d.light", Size: lightSize,
		Usage: gfx.BufferUniform | gfx.BufferCopyDst}); err != nil {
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
		VertexEntry: "vs_main", FragmentEntry: "fs_main", BindGroupLayouts: []gfx.BindGroupLayoutID{p.layout},
		VertexLayouts: [][]gfx.VertexBufferLayout{{{Stride: quadStride, Instance: true, Attributes: []gfx.VertexAttribute{
			{Format: gfx.VertexFloat32x4, Location: 0},
			{Format: gfx.VertexFloat32x4, Offset: 16, Location: 1},
			{Format: gfx.VertexFloat32x4, Offset: 32, Location: 2},
			{Format: gfx.VertexFloat32x4, Offset: 48, Location: 3},
		}}}},
	})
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
		keys = append(keys, Key(f))
		for _, s := range p.shaders {
			keys = append(keys, s.keys(f)...)
		}
	}
	return p.r.Pipelines().Prewarm(keys...)
}

// Set replaces the quads drawn from the next frame on. The pass keeps its
// own copy. It clears the light and the particles of [Pass.Show].
func (p *Pass) Set(quads []Quad) {
	p.quads, p.particles = append(p.quads[:0], quads...), p.particles[:0]
	p.light = [lightSize]byte{}
	p.releaseTextures()
	p.order(nil)
}

// Close releases the pass's resources after the frames that use them.
func (p *Pass) Close() {
	for _, b := range []*buffer{&p.buf, &p.partBuf} {
		if b.id != 0 {
			p.r.Defer(b.id.Resource())
			b.id, b.cap = 0, 0
		}
	}
	p.freeLooks()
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
	if len(p.quads)+len(p.particles) == 0 || ctx.Width == 0 || ctx.Height == 0 {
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
		if err := p.r.Device().WriteBuffer(p.uniform, 0, p.light[:]); err != nil {
			return err
		}
	}
	if (ctx.ViewIndex+1)*len(p.quads) > p.buf.cap || (ctx.ViewIndex+1)*len(p.particles) > p.partBuf.cap {
		return errors.New("scene2d: the scene changed inside a frame")
	}
	w, h := float32(ctx.Width), float32(ctx.Height)
	p.data = p.data[:0]
	for _, q := range p.quads {
		r := q.Rect
		c := q.Color
		p.data = appendFloats(p.data,
			2*float32(r.Min.X)/w-1, 1-2*float32(r.Min.Y)/h, 2*float32(r.Max.X)/w-1, 1-2*float32(r.Max.Y)/h,
			float32(c.R)/255, float32(c.G)/255, float32(c.B)/255, float32(c.A)/255,
			float32(r.Min.X), float32(r.Min.Y), float32(r.Max.X), float32(r.Max.Y),
			q.Light, q.Bevel, q.Height, q.Shine)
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
	c := ctx.Cmds
	c.BeginPass(gfx.RenderPassDesc{Label: "scene2d", Color: gfx.ColorAttachment{Target: ctx.Color, Load: ctx.ColorLoad, Clear: ctx.ClearColor},
		Width: ctx.Width, Height: ctx.Height})
	defer c.EndPass()
	ctx.ColorLoad = gfx.LoadKeep
	c.SetBindGroup(0, p.group)
	for _, run := range p.runs {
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
		}
		c.SetVertexBuffer(0, buf, at)
		c.Draw(6, uint32(run.count), 0, 0)
	}
	return nil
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
	size := max(n, 2*b.cap, 64)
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
