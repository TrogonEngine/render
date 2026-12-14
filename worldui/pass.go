package worldui

import (
	"cmp"
	_ "embed"
	"encoding/binary"
	"errors"
	"fmt"
	"math"
	"slices"

	"github.com/trogonengine/core/contracts/gfx"
)

// The pass's shader programs.
const (
	PanelShader = "trogon.worldui"
	ProbeShader = "trogon.worldui.probe"
)

//go:embed worldui.wgsl
var shaderWGSL string

const (
	panelStride = 36 // centre, right, up
	probeStride = 8  // the probed pixel
)

// Pass draws the panels on every view at [gfx.PassOverlay], after tone
// mapping: their texels are not lit, tone mapped or filtered, so a pixel
// shows exactly one texel's colour. Each pixel is tested against the
// view's scene depth (reverse-Z, from the depth prepass), so it needs the
// renderer's built-in passes. Panels do not write depth; nearer panels
// draw over farther ones.
type Pass struct {
	r           gfx.Renderer
	depthLayout gfx.BindGroupLayoutID
	panelLayout gfx.BindGroupLayoutID
	panels      []*Panel

	buf   gfx.BufferID
	cap   int // bytes the buffer holds
	slot  int // bytes per view this frame
	data  []byte
	order []*Panel

	frame  uint64
	depths map[gfx.TextureID]depthGroup

	probe struct {
		on, done bool
		view     int
		x, y     float32
		target   gfx.TextureID
	}
}

type depthGroup struct {
	group gfx.BindGroupID
	used  uint64
}

// Register adds the shaders and the pass to r. Call it once, outside a
// frame.
func Register(r gfx.Renderer) (*Pass, error) {
	p := &Pass{r: r, depths: map[gfx.TextureID]depthGroup{}}
	if err := p.register(); err != nil {
		p.Close()
		return nil, err
	}
	return p, nil
}

func (p *Pass) register() error {
	r, dev := p.r, p.r.Device()
	texture := func(label string, sample gfx.SampleType) (gfx.BindGroupLayoutID, error) {
		return dev.CreateBindGroupLayout(&gfx.BindGroupLayoutDesc{Label: label, Entries: []gfx.BindingLayout{
			{Binding: 0, Visibility: gfx.StageFragment, Type: gfx.BindingTexture, Sample: sample, View: gfx.TextureDim2D},
		}})
	}
	var err error
	if p.depthLayout, err = texture("worldui.depth", gfx.SampleDepth); err != nil {
		return err
	}
	if p.panelLayout, err = texture("worldui.panel", gfx.SampleUnfilterableFloat); err != nil {
		return err
	}
	vec3 := func(loc, off uint32) gfx.VertexAttribute {
		return gfx.VertexAttribute{Format: gfx.VertexFloat32x3, Offset: off, Location: loc}
	}
	err = r.RegisterShader(&gfx.ShaderProgram{
		Name: PanelShader, WGSL: shaderWGSL, Features: []string{"LINEAR_OUT"},
		VertexEntry: "vs_panel", FragmentEntry: "fs_panel",
		BindGroupLayouts: []gfx.BindGroupLayoutID{r.FrameLayout(), p.depthLayout, p.panelLayout},
		VertexLayouts: [][]gfx.VertexBufferLayout{{{Stride: panelStride, Instance: true, Attributes: []gfx.VertexAttribute{
			vec3(0, 0), vec3(1, 12), vec3(2, 24),
		}}}},
	})
	if err != nil {
		return err
	}
	err = r.RegisterShader(&gfx.ShaderProgram{
		Name: ProbeShader, WGSL: shaderWGSL,
		VertexEntry: "vs_probe", FragmentEntry: "fs_probe",
		BindGroupLayouts: []gfx.BindGroupLayoutID{r.FrameLayout(), p.depthLayout},
		VertexLayouts: [][]gfx.VertexBufferLayout{{{Stride: probeStride, Instance: true, Attributes: []gfx.VertexAttribute{
			{Format: gfx.VertexFloat32x2, Location: 0},
		}}}},
	})
	if err != nil {
		return err
	}
	return r.RegisterPass(gfx.PassOverlay, p)
}

// PanelKey is the panel pipeline on an output of format out.
func PanelKey(out gfx.TextureFormat) gfx.PipelineKey {
	var f uint32
	if out.IsSRGB() {
		f = 1 // LINEAR_OUT: the output encodes sRGB itself
	}
	return gfx.PipelineKey{Shader: PanelShader, Features: f, Topology: gfx.TriangleList, Cull: gfx.CullNone,
		Blend: gfx.BlendAlpha, ColorFormat: out}
}

// ProbeKey is the depth probe's pipeline.
func ProbeKey() gfx.PipelineKey {
	return gfx.PipelineKey{Shader: ProbeShader, Topology: gfx.TriangleList, Cull: gfx.CullNone,
		Blend: gfx.BlendOpaque, ColorFormat: gfx.FormatRGBA8Unorm}
}

// Prewarm builds the probe pipeline and the panel pipelines for the given
// output formats.
func (p *Pass) Prewarm(outputs ...gfx.TextureFormat) error {
	keys := []gfx.PipelineKey{ProbeKey()}
	for _, f := range outputs {
		keys = append(keys, PanelKey(f))
	}
	return p.r.Pipelines().Prewarm(keys...)
}

// NewPanel adds a panel to the pass. It draws from its first [Panel.Show].
func (p *Pass) NewPanel() *Panel {
	pl := &Panel{pass: p}
	p.panels = append(p.panels, pl)
	return pl
}

// SetProbe makes every following frame record the scene depth under the
// pixel at (x, y) of view, for [Pass.ProbeDepth].
func (p *Pass) SetProbe(view int, x, y float32) {
	p.probe.on, p.probe.done = true, false
	p.probe.view, p.probe.x, p.probe.y = view, x, y
}

// ClearProbe stops recording the scene depth.
func (p *Pass) ClearProbe() { p.probe.on, p.probe.done = false, false }

// ProbeDepth returns the reverse-Z scene depth that the last frame drawn
// recorded under the probed pixel: 0 where nothing was drawn, larger for
// nearer geometry. It waits for the GPU to finish that frame, so call it
// on pointer presses and releases, not every frame.
func (p *Pass) ProbeDepth() (float32, error) {
	if !p.probe.on || !p.probe.done {
		return 0, errors.New("worldui: no frame has probed the depth since SetProbe")
	}
	var b [4]byte
	if err := gfx.ReadPixels(p.r.Device(), p.probe.target, gfx.FormatRGBA8Unorm, b[:]); err != nil {
		return 0, err
	}
	return math.Float32frombits(binary.LittleEndian.Uint32(b[:])), nil
}

// Close releases the pass's panels and GPU objects after the frames that
// use them. The pass stays registered and draws nothing; do not use it or
// build its pipelines again.
func (p *Pass) Close() {
	for _, l := range []*gfx.BindGroupLayoutID{&p.depthLayout, &p.panelLayout} {
		if *l != 0 {
			p.r.Defer(l.Resource())
			*l = 0
		}
	}
	for len(p.panels) > 0 {
		p.panels[0].Close()
	}
	for k, d := range p.depths {
		p.r.Defer(d.group.Resource())
		delete(p.depths, k)
	}
	if p.buf != 0 {
		p.r.Defer(p.buf.Resource())
		p.buf, p.cap = 0, 0
	}
	if p.probe.target != 0 {
		p.r.Defer(p.probe.target.Resource())
		p.probe.target = 0
	}
	p.ClearProbe()
}

// Name implements [gfx.Pass].
func (*Pass) Name() string { return "worldui" }

// OwnTargets implements [gfx.TargetPass]: the pass draws colour alone and
// reads the depth target as a texture.
func (*Pass) OwnTargets() bool { return true }

// Encode implements [gfx.Pass]. Each view gets its own part of the
// instance buffer: the panels back to front, then the probed pixel.
func (p *Pass) Encode(ctx *gfx.PassContext) error {
	p.order = p.order[:0]
	for _, pl := range p.panels {
		if pl.shown() {
			p.order = append(p.order, pl)
		}
	}
	if len(p.order) == 0 && !p.probe.on {
		return nil
	}
	if ctx.ViewIndex == 0 {
		if err := p.begin(len(ctx.Packet.Views)); err != nil {
			return err
		}
	}
	probe := p.probe.on && p.probe.view == ctx.ViewIndex
	if len(p.order) == 0 && !probe || ctx.Width == 0 || ctx.Height == 0 {
		return nil
	}
	if (ctx.ViewIndex+1)*p.slot > p.cap || len(p.order)*panelStride+probeStride > p.slot {
		return fmt.Errorf("worldui: panels changed inside a frame")
	}
	depth, err := p.depthGroup(ctx.DepthTarget)
	if err != nil {
		return err
	}
	// Back to front: the camera looks down -Z.
	z := ctx.View.View.Row(2)
	slices.SortStableFunc(p.order, func(a, b *Panel) int {
		return cmp.Compare(z.Dot(a.Center.Vec4(1)), z.Dot(b.Center.Vec4(1)))
	})
	p.data = p.data[:0]
	for _, pl := range p.order {
		p.data = appendFloats(p.data, pl.Center[:]...)
		p.data = appendFloats(p.data, pl.Right[:]...)
		p.data = appendFloats(p.data, pl.Up[:]...)
	}
	probeAt := len(p.data)
	p.data = appendFloats(p.data, p.probe.x, p.probe.y)
	offset := uint64(ctx.ViewIndex * p.slot)
	if err := p.r.Device().WriteBuffer(p.buf, offset, p.data); err != nil {
		return err
	}
	c := ctx.Cmds
	if len(p.order) > 0 {
		pipe, err := ctx.Pipelines.Get(PanelKey(ctx.ColorFormat))
		if err != nil {
			return err
		}
		c.BeginPass(gfx.RenderPassDesc{Label: "worldui", Color: gfx.ColorAttachment{Target: ctx.Color, Load: ctx.ColorLoad, Clear: ctx.ClearColor},
			Width: ctx.Width, Height: ctx.Height})
		c.SetPipeline(pipe)
		c.SetBindGroup(0, ctx.FrameGroup)
		c.SetBindGroup(1, depth)
		for i, pl := range p.order {
			c.SetBindGroup(2, pl.group)
			c.SetVertexBuffer(0, p.buf, offset+uint64(i*panelStride))
			c.Draw(6, 1, 0, 0)
		}
		c.EndPass()
		ctx.ColorLoad = gfx.LoadKeep
	}
	if probe {
		pipe, err := ctx.Pipelines.Get(ProbeKey())
		if err != nil {
			return err
		}
		c.BeginPass(gfx.RenderPassDesc{Label: "worldui.probe", Color: gfx.ColorAttachment{Target: p.probe.target, Load: gfx.LoadClear},
			Width: 1, Height: 1})
		c.SetPipeline(pipe)
		c.SetBindGroup(0, ctx.FrameGroup)
		c.SetBindGroup(1, depth)
		c.SetVertexBuffer(0, p.buf, offset+uint64(probeAt))
		c.Draw(3, 1, 0, 0)
		c.EndPass()
		p.probe.done = true
	}
	return nil
}

// begin sizes the frame's buffers and drops depth bind groups of targets
// no view used last frame.
func (p *Pass) begin(views int) error {
	p.frame++
	for k, d := range p.depths {
		if d.used+1 < p.frame {
			p.r.Defer(d.group.Resource())
			delete(p.depths, k)
		}
	}
	p.slot = len(p.panels)*panelStride + probeStride
	if n := p.slot * views; n > p.cap {
		size := max(n, 2*p.cap, 1024)
		buf, err := p.r.Device().CreateBuffer(&gfx.BufferDesc{Label: "worldui.instances", Size: uint64(size),
			Usage: gfx.BufferVertex | gfx.BufferCopyDst, Tag: gfx.MemInstance})
		if err != nil {
			return err
		}
		if p.buf != 0 {
			p.r.Defer(p.buf.Resource())
		}
		p.buf, p.cap = buf, size
	}
	if p.probe.on && p.probe.target == 0 {
		t, err := p.r.Device().CreateTexture(&gfx.TextureDesc{Label: "worldui.probe", Width: 1, Height: 1,
			Format: gfx.FormatRGBA8Unorm, Usage: gfx.TextureRenderTarget | gfx.TextureCopySrc, Tag: gfx.MemRenderTarget})
		if err != nil {
			return err
		}
		p.probe.target = t
	}
	return nil
}

// depthGroup binds a view's depth target, which changes when it resizes.
func (p *Pass) depthGroup(t gfx.TextureID) (gfx.BindGroupID, error) {
	if d, ok := p.depths[t]; ok {
		d.used = p.frame
		p.depths[t] = d
		return d.group, nil
	}
	g, err := p.r.Device().CreateBindGroup(&gfx.BindGroupDesc{Label: "worldui.depth", Layout: p.depthLayout,
		Entries: []gfx.BindGroupEntry{{Binding: 0, Texture: t}}})
	if err != nil {
		return 0, err
	}
	p.depths[t] = depthGroup{g, p.frame}
	return g, nil
}

func appendFloats(b []byte, f ...float32) []byte {
	for _, v := range f {
		b = binary.LittleEndian.AppendUint32(b, math.Float32bits(v))
	}
	return b
}
