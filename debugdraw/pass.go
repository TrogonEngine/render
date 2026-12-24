// Package debugdraw draws lines and wire shapes in the 3D scene, for
// colliders, paths, sight lines and editor gizmos.
//
// Lines keep a constant width in pixels, are not lit or tone mapped, and
// are tested against the scene's depth. They stay until [Pass.Clear].
package debugdraw

import (
	_ "embed"
	"encoding/binary"
	"math"

	"github.com/go-gl/mathgl/mgl32"

	"github.com/trogonengine/core/contracts/gfx"
)

// Shader is the name of the pass's program.
const Shader = "trogon.debugdraw"

//go:embed debugdraw.wgsl
var shaderWGSL string

const (
	stride = 48 // both ends, colour, width, hidden share

	// MaxLines is how many segments the pass keeps. [Pass.Dropped] counts
	// those added beyond it.
	MaxLines = 1 << 18
)

// Style is how a line looks.
type Style struct {
	// Color is linear RGB and opacity, shown without exposure or tone
	// mapping.
	Color mgl32.Vec4
	// Width is in output pixels. Zero or less draws one pixel.
	Width float32
	// Hidden is the share of the opacity kept where opaque or masked
	// geometry covers the line: 0 hides it, 1 draws it on top.
	Hidden float32
}

// Pass holds the lines and draws them on every view after tone mapping. It
// needs the renderer's built-in passes. Use it on the render thread, between
// frames.
type Pass struct {
	r       gfx.Renderer
	layout  gfx.BindGroupLayoutID
	data    []byte
	dropped int
	edits   uint64
	closed  bool

	buf    gfx.BufferID
	cap    int
	stale  bool   // data changed since the upload
	frame  uint64 // counts drawn frames, to age depths
	view   int    // last view encoded
	depths map[gfx.TextureID]depthGroup
}

type depthGroup struct {
	group gfx.BindGroupID
	used  uint64
}

// Register adds the shader and the pass to r. Call it once, outside a frame.
func Register(r gfx.Renderer) (*Pass, error) {
	p := &Pass{r: r, depths: map[gfx.TextureID]depthGroup{}}
	if err := p.register(); err != nil {
		p.Close()
		return nil, err
	}
	return p, nil
}

func (p *Pass) register() error {
	var err error
	p.layout, err = p.r.Device().CreateBindGroupLayout(&gfx.BindGroupLayoutDesc{Label: "debugdraw.depth", Entries: []gfx.BindingLayout{
		{Binding: 0, Visibility: gfx.StageFragment, Type: gfx.BindingTexture, Sample: gfx.SampleDepth, View: gfx.TextureDim2D},
	}})
	if err != nil {
		return err
	}
	err = p.r.RegisterShader(&gfx.ShaderProgram{
		Name: Shader, WGSL: shaderWGSL, Features: []string{"LINEAR_OUT"},
		VertexEntry: "vs_main", FragmentEntry: "fs_main",
		BindGroupLayouts: []gfx.BindGroupLayoutID{p.r.FrameLayout(), p.layout},
		VertexLayouts: [][]gfx.VertexBufferLayout{{{Stride: stride, Instance: true, Attributes: []gfx.VertexAttribute{
			{Format: gfx.VertexFloat32x3, Offset: 0, Location: 0},
			{Format: gfx.VertexFloat32x3, Offset: 12, Location: 1},
			{Format: gfx.VertexFloat32x4, Offset: 24, Location: 2},
			{Format: gfx.VertexFloat32x2, Offset: 40, Location: 3},
		}}}},
	})
	if err != nil {
		return err
	}
	return p.r.RegisterPass(gfx.PassOverlay, p)
}

// Key is the pass's pipeline on an output of format out.
func Key(out gfx.TextureFormat) gfx.PipelineKey {
	var f uint32
	if out.IsSRGB() || out == gfx.FormatRGBA16Float {
		f = 1 // LINEAR_OUT
	}
	return gfx.PipelineKey{Shader: Shader, Features: f, Topology: gfx.TriangleList, Cull: gfx.CullNone,
		Blend: gfx.BlendAlpha, ColorFormat: out}
}

// Prewarm builds the pipelines for the given output formats, so the first
// line does not wait for a compile.
func (p *Pass) Prewarm(outputs ...gfx.TextureFormat) error {
	keys := make([]gfx.PipelineKey, len(outputs))
	for i, f := range outputs {
		keys[i] = Key(f)
	}
	return p.r.Pipelines().Prewarm(keys...)
}

// Line adds a segment from a to b in the packet's world space. A segment
// with a value that is not finite is left out.
func (p *Pass) Line(a, b mgl32.Vec3, s Style) {
	if p.closed || !finite(a[:]) || !finite(b[:]) || !finite(s.Color[:]) || !finite([]float32{s.Width, s.Hidden}) {
		return
	}
	if len(p.data) >= MaxLines*stride {
		p.dropped++
		return
	}
	if s.Width <= 0 {
		s.Width = 1
	}
	p.data = appendFloats(p.data, a[:]...)
	p.data = appendFloats(p.data, b[:]...)
	p.data = appendFloats(p.data, max(0, s.Color[0]), max(0, s.Color[1]), max(0, s.Color[2]), min(1, max(0, s.Color[3])))
	p.data = appendFloats(p.data, s.Width, min(1, max(0, s.Hidden)))
	p.changed()
}

// Clear removes every line. Call it before adding the lines of a new frame.
func (p *Pass) Clear() {
	if len(p.data) == 0 {
		return
	}
	p.data, p.dropped = p.data[:0], 0
	p.changed()
}

func (p *Pass) changed() { p.edits, p.stale = p.edits+1, true }

// Lines is how many segments the next frame draws.
func (p *Pass) Lines() int { return len(p.data) / stride }

// Dropped is how many segments did not fit since the last Clear.
func (p *Pass) Dropped() int { return p.dropped }

// ViewRevision tells a renderer that reuses unchanged views to draw again
// after the lines change.
func (p *Pass) ViewRevision() uint64 { return p.edits }

// Name implements [gfx.Pass].
func (*Pass) Name() string { return "debugdraw" }

// OwnTargets implements [gfx.TargetPass]: the pass draws colour alone and
// reads the depth target as a texture.
func (*Pass) OwnTargets() bool { return true }

// Encode implements [gfx.Pass].
func (p *Pass) Encode(ctx *gfx.PassContext) error {
	if p.closed || len(p.data) == 0 || ctx.Width == 0 || ctx.Height == 0 {
		return nil
	}
	if err := p.upload(); err != nil {
		return err
	}
	if ctx.ViewIndex <= p.view {
		p.age()
	}
	p.view = ctx.ViewIndex
	depth, err := p.depthGroup(ctx.DepthTarget)
	if err != nil {
		return err
	}
	pipe, err := ctx.Pipelines.Get(Key(ctx.ColorFormat))
	if err != nil {
		return err
	}
	c := ctx.Cmds
	c.BeginPass(gfx.RenderPassDesc{Label: "debugdraw", Color: gfx.ColorAttachment{Target: ctx.Color, Load: ctx.ColorLoad, Clear: ctx.ClearColor},
		Width: ctx.Width, Height: ctx.Height})
	c.SetPipeline(pipe)
	c.SetBindGroup(0, ctx.FrameGroup)
	c.SetBindGroup(1, depth)
	c.SetVertexBuffer(0, p.buf, 0)
	c.Draw(6, uint32(p.Lines()), 0, 0)
	c.EndPass()
	ctx.ColorLoad = gfx.LoadKeep
	return nil
}

// age starts a frame and drops the bind groups of depth targets that no
// view used in the last one.
func (p *Pass) age() {
	p.frame++
	for k, d := range p.depths {
		if d.used+1 < p.frame {
			p.r.Defer(d.group.Resource())
			delete(p.depths, k)
		}
	}
}

// depthGroup binds a view's depth target, which changes when it resizes.
func (p *Pass) depthGroup(t gfx.TextureID) (gfx.BindGroupID, error) {
	if d, ok := p.depths[t]; ok {
		p.depths[t] = depthGroup{d.group, p.frame}
		return d.group, nil
	}
	g, err := p.r.Device().CreateBindGroup(&gfx.BindGroupDesc{Label: "debugdraw.depth", Layout: p.layout,
		Entries: []gfx.BindGroupEntry{{Binding: 0, Texture: t}}})
	if err != nil {
		return 0, err
	}
	p.depths[t] = depthGroup{g, p.frame}
	return g, nil
}

func (p *Pass) upload() error {
	if !p.stale {
		return nil
	}
	if n := len(p.data); n > p.cap {
		size := max(n, 2*p.cap, 64*stride)
		buf, err := p.r.Device().CreateBuffer(&gfx.BufferDesc{Label: "debugdraw.lines", Size: uint64(size),
			Usage: gfx.BufferVertex | gfx.BufferCopyDst, Tag: gfx.MemInstance})
		if err != nil {
			return err
		}
		p.r.Defer(p.buf.Resource())
		p.buf, p.cap = buf, size
	}
	if err := p.r.Device().WriteBuffer(p.buf, 0, p.data); err != nil {
		return err
	}
	p.stale = false
	return nil
}

// Close removes the lines and frees the GPU objects after the frames that
// use them. The pass stays registered and draws nothing.
func (p *Pass) Close() {
	p.Clear()
	p.closed = true
	for k, d := range p.depths {
		p.r.Defer(d.group.Resource())
		delete(p.depths, k)
	}
	p.r.Defer(p.buf.Resource())
	p.r.Defer(p.layout.Resource())
	p.buf, p.cap, p.layout = 0, 0, 0
}

func finite(v []float32) bool {
	for _, x := range v {
		if math.IsNaN(float64(x)) || math.IsInf(float64(x), 0) {
			return false
		}
	}
	return true
}

func appendFloats(b []byte, v ...float32) []byte {
	for _, x := range v {
		b = binary.LittleEndian.AppendUint32(b, math.Float32bits(x))
	}
	return b
}
