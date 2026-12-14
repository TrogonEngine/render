package scene2d

import (
	_ "embed"
	"encoding/binary"
	"fmt"
	"image"
	"image/color"
	"math"

	"github.com/trogonengine/core/contracts/gfx"
)

// ShaderName is the overlay's shader program.
const ShaderName = "trogon.scene2d"

//go:embed scene2d.wgsl
var shaderWGSL string

// quadStride is one instance: a clip-space rectangle and an sRGB colour.
const quadStride = 32

// Quad is a filled rectangle in a view's pixels, origin at the top left.
// Its colour is sRGB, as an image stores it.
type Quad struct {
	Rect  image.Rectangle
	Color color.NRGBA
}

// Pass draws quads over every view after tone mapping, at
// [gfx.PassOverlay]. The quads are not lit, tone mapped or depth tested:
// an opaque quad's pixels are exactly its colour, so a 2D scene drawn with
// it can be hit-tested pixel for pixel. Later quads cover earlier ones.
type Pass struct {
	r     gfx.Renderer
	quads []Quad
	buf   gfx.BufferID
	cap   int // quads the buffer holds
	data  []byte
	err   error
}

// Register adds the overlay shader and pass to r. Call it once, outside a
// frame.
func Register(r gfx.Renderer) (*Pass, error) {
	err := r.RegisterShader(&gfx.ShaderProgram{
		Name: ShaderName, WGSL: shaderWGSL, Features: []string{"LINEAR_OUT"},
		VertexEntry: "vs_main", FragmentEntry: "fs_main",
		VertexLayouts: [][]gfx.VertexBufferLayout{{{Stride: quadStride, Instance: true, Attributes: []gfx.VertexAttribute{
			{Format: gfx.VertexFloat32x4, Location: 0},
			{Format: gfx.VertexFloat32x4, Offset: 16, Location: 1},
		}}}},
	})
	if err != nil {
		return nil, err
	}
	p := &Pass{r: r}
	if err := r.RegisterPass(gfx.PassOverlay, p); err != nil {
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

// Prewarm builds the pass's pipelines for the given output formats.
func (p *Pass) Prewarm(outputs ...gfx.TextureFormat) error {
	keys := make([]gfx.PipelineKey, len(outputs))
	for i, f := range outputs {
		keys[i] = Key(f)
	}
	return p.r.Pipelines().Prewarm(keys...)
}

// Set replaces the quads drawn from the next frame on. The pass keeps its
// own copy.
func (p *Pass) Set(quads []Quad) { p.quads = append(p.quads[:0], quads...) }

// Close releases the pass's buffer after the frames that use it.
func (p *Pass) Close() {
	if p.buf != 0 {
		p.r.Defer(p.buf.Resource())
		p.buf, p.cap = 0, 0
	}
}

// Name implements [gfx.Pass].
func (*Pass) Name() string { return "scene2d" }

// OwnTargets implements [gfx.TargetPass]: the overlay draws colour alone.
func (*Pass) OwnTargets() bool { return true }

// Encode implements [gfx.Pass]. Each view gets its own part of the buffer,
// so the views of one frame do not overwrite each other's quads.
func (p *Pass) Encode(ctx *gfx.PassContext) error {
	n := len(p.quads)
	if n == 0 || ctx.Width == 0 || ctx.Height == 0 {
		return nil
	}
	if ctx.ViewIndex == 0 {
		if err := p.grow(n * len(ctx.Packet.Views)); err != nil {
			return err
		}
	}
	if (ctx.ViewIndex+1)*n > p.cap {
		return fmt.Errorf("scene2d: quads changed inside a frame")
	}
	pipe, err := ctx.Pipelines.Get(Key(ctx.ColorFormat))
	if err != nil {
		return err
	}
	p.data = p.data[:0]
	w, h := float32(ctx.Width), float32(ctx.Height)
	for _, q := range p.quads {
		r := q.Rect
		c := q.Color
		p.data = appendFloats(p.data,
			2*float32(r.Min.X)/w-1, 1-2*float32(r.Min.Y)/h, 2*float32(r.Max.X)/w-1, 1-2*float32(r.Max.Y)/h,
			float32(c.R)/255, float32(c.G)/255, float32(c.B)/255, float32(c.A)/255)
	}
	offset := uint64(ctx.ViewIndex*n) * quadStride
	if err := p.r.Device().WriteBuffer(p.buf, offset, p.data); err != nil {
		return err
	}
	c := ctx.Cmds
	c.BeginPass(gfx.RenderPassDesc{Label: "scene2d", Color: gfx.ColorAttachment{Target: ctx.Color, Load: ctx.ColorLoad, Clear: ctx.ClearColor},
		Width: ctx.Width, Height: ctx.Height})
	c.SetPipeline(pipe)
	c.SetVertexBuffer(0, p.buf, offset)
	c.Draw(6, uint32(n), 0, 0)
	c.EndPass()
	ctx.ColorLoad = gfx.LoadKeep
	return nil
}

// grow makes the buffer hold at least n quads.
func (p *Pass) grow(n int) error {
	if n <= p.cap {
		return nil
	}
	size := max(n, 2*p.cap, 64)
	buf, err := p.r.Device().CreateBuffer(&gfx.BufferDesc{Label: "scene2d.quads", Size: uint64(size * quadStride),
		Usage: gfx.BufferVertex | gfx.BufferCopyDst, Tag: gfx.MemInstance})
	if err != nil {
		return err
	}
	p.Close()
	p.buf, p.cap = buf, size
	return nil
}

func appendFloats(b []byte, f ...float32) []byte {
	for _, v := range f {
		b = binary.LittleEndian.AppendUint32(b, math.Float32bits(v))
	}
	return b
}
