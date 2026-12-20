// Package screenui draws the screens of a game over its frame on the graphics
// card, with panes of glass that show the frame behind them.
//
// It knows no UI library. A [Layer] has a picture and the uniforms of its
// panes, and [Register] takes the shader that draws one. With
// github.com/trogonengine/ui that is glass.Shader, and the layers are those of
// game.UI:
//
//	pass, err := screenui.Register(renderer, glass.Shader)
//
//	var layers []screenui.Layer // in every frame, before Render
//	for _, l := range ui.Layers() {
//		out := screenui.Layer{Image: l.Image, Changed: l.Changed, Opacity: l.Opacity}
//		for _, p := range l.Panes {
//			u := p.Uniforms(width, height, l.Plain)
//			out.Panes = append(out.Panes, screenui.Pane{Uniforms: glass.Bytes(u), Blur: p.Material.Blur * p.Scale})
//		}
//		layers = append(layers, out)
//	}
//	err = pass.Show(layers)
//
// UI.Layers says once that a picture has changed, so pass on every result.
// When a painter tracks the area it redrew in a retained image, set
// Layer.Dirty to that rectangle to limit the upload.
package screenui

import (
	_ "embed"
	"encoding/binary"
	"errors"
	"fmt"
	"image"
	"math"
	"slices"

	"github.com/trogonengine/core/contracts/gfx"
)

// The pass's shader programs.
const (
	CopyShader  = "trogon.screenui.copy"
	FitShader   = "trogon.screenui.fit"
	GlassShader = "trogon.screenui.glass"
)

//go:embed screenui.wgsl
var shaderWGSL string

// UniformSize is the most bytes that the uniforms of a [Pane] can have.
const UniformSize = 256

const (
	// screenFormat has sRGB values that are blended as they are, which is how
	// a UI library draws its pictures.
	screenFormat = gfx.FormatRGBA8Unorm
	maxLevel     = 5 // of the smaller copies: 1/32
	encodeOut    = 1 // ENCODE
	decodeOut    = 2 // DECODE
)

// Layer is a screen over the frame.
type Layer struct {
	// Image is the picture, as large as the view, with sRGB values and
	// premultiplied alpha. nil has only the Panes.
	Image *image.RGBA
	// Changed is whether Image has other pixels than in the last
	// [Pass.Show]. Another Image is always uploaded.
	Changed bool
	// Dirty optionally bounds all changed pixels in Image coordinates.
	// A nonempty rectangle implies Changed and must lie inside Image.Rect.
	// Changed with an empty Dirty uploads the entire image. New images,
	// backing stores and devices without region writes also use full uploads.
	Dirty image.Rectangle
	// Opacity is for the picture, from 0 to 1. Panes have theirs in their
	// uniforms.
	Opacity float32
	// Panes are below Image, and show what is below them, with the layers
	// before. Those of one layer do not show each other.
	Panes []Pane
}

// Pane is a piece of glass.
type Pane struct {
	// Uniforms are for the shader, at most [UniformSize] bytes.
	Uniforms []byte
	// Blur is how far the shader blurs, in pixels. A wide blur gets a
	// smaller copy of the frame, so that a few samples are enough.
	Blur float32
}

func (p *Pane) level() int {
	if !(p.Blur > 2) {
		return 0
	}
	return min(int(math.Round(math.Log2(float64(p.Blur)*.55))), maxLevel)
}

// Pass draws the layers at [gfx.PassUI], after tone mapping and everything
// else in the view. A renderer with this pass draws the window's frame into a
// texture and copies it, instead of into the window.
type Pass struct {
	// View is the index of the view that has the layers.
	View int

	r       gfx.Renderer
	glass   bool
	layout  gfx.BindGroupLayoutID
	sampler gfx.SamplerID

	layers []layer // those with their texture, also if they are not shown
	shown  int
	packed []byte // temporary packed rows shared by all layer uploads

	buf  gfx.BufferID // one slot for each layer, and then for each pane
	size int          // slots that fit
	data []byte

	screen gfx.TextureID   // the frame with the layers so far
	copies []gfx.TextureID // of it, each half as large as the one before
	w, h   uint32

	frame  uint64
	groups map[binding]group
}

// Stats describes the screen targets and resources currently retained by a pass.
type Stats struct {
	Width, Height uint32
	Layers        int
	Copies        int // reduced-resolution textures for glass
}

// Stats returns a snapshot on the render thread between frames.
func (p *Pass) Stats() Stats {
	return Stats{Width: p.w, Height: p.h, Layers: len(p.layers), Copies: len(p.copies)}
}

type layer struct {
	image   *image.RGBA
	texture gfx.TextureID
	bounds  image.Rectangle
	first   *byte // identifies a replaced pixel slice even when Image is reused
	opacity float32
	panes   []Pane
}

type binding struct {
	slot    int
	texture gfx.TextureID
}

type group struct {
	id   gfx.BindGroupID
	used uint64
}

// Register adds the shaders and the pass to r. Call it once, outside a frame.
//
// glass is the WGSL that draws a pane, or "" for screens without any. It has
// the entry points vs_main and fs_main, gets four vertices as a triangle strip
// and returns premultiplied sRGB values. Its group 0 has the uniforms at
// binding 0, a copy of the frame with sRGB values at 1 and a sampler at 2. The
// copy can be smaller than the frame and always shows all of it, so sample
// it at a pixel divided by the size of the view.
func Register(r gfx.Renderer, glass string) (*Pass, error) {
	p := &Pass{r: r, glass: glass != "", groups: map[binding]group{}}
	if err := p.register(glass); err != nil {
		p.Close()
		return nil, err
	}
	return p, nil
}

func (p *Pass) register(glass string) error {
	dev := p.r.Device()
	var err error
	p.layout, err = dev.CreateBindGroupLayout(&gfx.BindGroupLayoutDesc{Label: "screenui", Entries: []gfx.BindingLayout{
		{Binding: 0, Visibility: gfx.StageVertex | gfx.StageFragment, Type: gfx.BindingUniformBuffer},
		{Binding: 1, Visibility: gfx.StageFragment, Type: gfx.BindingTexture, Sample: gfx.SampleFloat, View: gfx.TextureDim2D},
		{Binding: 2, Visibility: gfx.StageFragment, Type: gfx.BindingSampler},
	}})
	if err != nil {
		return err
	}
	p.sampler, err = dev.CreateSampler(&gfx.SamplerDesc{Label: "screenui", Filter: gfx.FilterLinear, MipFilter: gfx.FilterLinear, Address: gfx.AddressClamp})
	if err != nil {
		return err
	}
	programs := []gfx.ShaderProgram{
		{Name: CopyShader, WGSL: shaderWGSL, Features: []string{"ENCODE", "DECODE"}, FragmentEntry: "fs_copy"},
		{Name: FitShader, WGSL: shaderWGSL, FragmentEntry: "fs_fit"},
	}
	if glass != "" {
		programs = append(programs, gfx.ShaderProgram{Name: GlassShader, WGSL: glass, FragmentEntry: "fs_main"})
	}
	for i := range programs {
		programs[i].VertexEntry, programs[i].BindGroupLayouts = "vs_main", []gfx.BindGroupLayoutID{p.layout}
		if err := p.r.RegisterShader(&programs[i]); err != nil {
			return err
		}
	}
	return p.r.RegisterPass(gfx.PassUI, p)
}

func copyKey(features uint32, out gfx.TextureFormat) gfx.PipelineKey {
	return gfx.PipelineKey{Shader: CopyShader, Features: features, Topology: gfx.TriangleList, Cull: gfx.CullNone, Blend: gfx.BlendOpaque, ColorFormat: out}
}

func inKey(from gfx.TextureFormat) gfx.PipelineKey {
	if from.IsSRGB() {
		return copyKey(encodeOut, screenFormat) // it is read as linear values
	}
	return copyKey(0, screenFormat)
}

func outKey(out gfx.TextureFormat) gfx.PipelineKey {
	if out.IsSRGB() {
		return copyKey(decodeOut, out)
	}
	return copyKey(0, out)
}

func fitKey(blend gfx.BlendMode) gfx.PipelineKey {
	return gfx.PipelineKey{Shader: FitShader, Topology: gfx.TriangleList, Cull: gfx.CullNone, Blend: blend, ColorFormat: screenFormat}
}

func glassKey() gfx.PipelineKey {
	return gfx.PipelineKey{Shader: GlassShader, Topology: gfx.TriangleStrip, Cull: gfx.CullNone, Blend: gfx.BlendPremultiplied, ColorFormat: screenFormat}
}

// Prewarm builds the pipelines for views of these formats, such as that of
// the window. Without it the first frame with a screen does it.
func (p *Pass) Prewarm(outputs ...gfx.TextureFormat) error {
	keys := []gfx.PipelineKey{copyKey(0, screenFormat), fitKey(gfx.BlendOpaque), fitKey(gfx.BlendPremultiplied)}
	if p.glass {
		keys = append(keys, glassKey())
	}
	for _, f := range outputs {
		for _, k := range []gfx.PipelineKey{inKey(f), outKey(f)} {
			if !slices.Contains(keys, k) {
				keys = append(keys, k)
			}
		}
	}
	return p.r.Pipelines().Prewarm(keys...)
}

// Show sets the layers for the next frames, from the back to the front, and
// uploads the pictures that have changed. Without layers the pass costs only
// the copy into the window. Call it on the goroutine that renders, outside a
// frame. After an error the layers are those of before, and all pictures
// are uploaded again.
func (p *Pass) Show(layers []Layer) (err error) {
	defer func() {
		if err != nil {
			// A caller may already have consumed its damage list. Require
			// a complete picture on retry, including after validation errors.
			for j := range p.layers {
				p.layers[j].image = nil
				p.layers[j].first = nil
			}
		}
	}()
	for i := range layers {
		l := &layers[i]
		if img := l.Image; img != nil {
			w, h := img.Rect.Dx(), img.Rect.Dy()
			if w <= 0 || h <= 0 || w > len(img.Pix)/4 || img.Stride != 4*w || h > len(img.Pix)/img.Stride {
				return fmt.Errorf("screenui: the picture of layer %d is %v with %d bytes", i, img.Rect, len(img.Pix))
			}
		}
		if !l.Dirty.Empty() && (l.Image == nil || !l.Dirty.In(l.Image.Rect)) {
			return fmt.Errorf("screenui: invalid dirty rectangle %v for layer %d", l.Dirty, i)
		}
		if len(l.Panes) > 0 && !p.glass {
			return errors.New("screenui: there is no shader for glass, see Register")
		}
		for j := range l.Panes {
			if n := len(l.Panes[j].Uniforms); n == 0 || n > UniformSize {
				return fmt.Errorf("screenui: pane %d of layer %d has %d bytes of uniforms", j, i, n)
			}
		}
	}
	for len(p.layers) < len(layers) {
		p.layers = append(p.layers, layer{})
	}
	for i := range layers {
		if err := p.upload(&p.layers[i], &layers[i]); err != nil {
			return err
		}
	}
	for i := range layers {
		l := &p.layers[i]
		l.opacity = min(max(layers[i].Opacity, 0), 1)
		if l.image == nil || layers[i].Opacity != layers[i].Opacity {
			l.opacity = 0
		}
		l.panes = append(l.panes[:0], layers[i].Panes...)
	}
	for i := len(layers); i < len(p.layers); i++ { // a closed menu frees its texture
		p.r.Defer(p.layers[i].texture.Resource())
	}
	p.layers, p.shown = slices.Delete(p.layers, len(layers), len(p.layers)), len(layers)
	return nil
}

func (p *Pass) upload(l *layer, from *Layer) error {
	img := from.Image
	if img == nil {
		l.image, l.first = nil, nil
		return nil
	}
	if img == l.image && img.Rect == l.bounds && l.first == &img.Pix[0] {
		if from.Dirty.Empty() {
			if !from.Changed {
				return nil
			}
		} else if from.Dirty != img.Rect {
			if writer, ok := p.r.Device().(regionWriter); ok {
				r := from.Dirty.Sub(img.Rect.Min)
				return writer.WriteTextureRegion(l.texture, uint32(r.Min.X), uint32(r.Min.Y), uint32(r.Dx()), uint32(r.Dy()), p.pack(img, from.Dirty))
			}
		}
	}
	dev, size := p.r.Device(), img.Rect.Size()
	if l.texture == 0 || l.bounds.Size() != size {
		t, err := dev.CreateTexture(&gfx.TextureDesc{Label: "screenui.layer", Width: uint32(size.X), Height: uint32(size.Y),
			Format: screenFormat, Usage: gfx.TextureSampled | gfx.TextureCopyDst, Tag: gfx.MemTexture})
		if err != nil {
			return err
		}
		if l.texture != 0 {
			p.r.Defer(l.texture.Resource())
		}
		l.texture, l.bounds = t, img.Rect
	}
	if err := dev.WriteTexture(l.texture, 0, 0, img.Pix[:img.Stride*size.Y]); err != nil {
		return err
	}
	l.image, l.bounds, l.first = img, img.Rect, &img.Pix[0]
	return nil
}

// regionWriter takes tightly packed RGBA8 rows and copies them before returning.
type regionWriter interface {
	WriteTextureRegion(id gfx.TextureID, x, y, width, height uint32, data []byte) error
}

func (p *Pass) pack(img *image.RGBA, dirty image.Rectangle) []byte {
	start := img.PixOffset(dirty.Min.X, dirty.Min.Y)
	row := dirty.Dx() * 4
	size := row * dirty.Dy()
	if dirty.Dy() == 1 || row == img.Stride {
		return img.Pix[start : start+size]
	}
	p.packed = slices.Grow(p.packed[:0], size)[:size]
	for y := range dirty.Dy() {
		i := start + y*img.Stride
		copy(p.packed[y*row:], img.Pix[i:i+row])
	}
	return p.packed
}

// Close releases the pass's GPU objects after the frames that use them. The
// pass stays registered and draws nothing; do not use it again.
func (p *Pass) Close() {
	for i := range p.layers {
		p.r.Defer(p.layers[i].texture.Resource())
	}
	p.layers, p.shown, p.packed = nil, 0, nil
	p.freeScreens()
	for k, g := range p.groups {
		p.r.Defer(g.id.Resource())
		delete(p.groups, k)
	}
	p.r.Defer(p.buf.Resource())
	p.r.Defer(p.layout.Resource())
	p.r.Defer(p.sampler.Resource())
	p.buf, p.size, p.layout, p.sampler = 0, 0, 0, 0
}

func (p *Pass) freeScreens() {
	p.r.Defer(p.screen.Resource())
	for _, t := range p.copies {
		p.r.Defer(t.Resource())
	}
	p.screen, p.copies = 0, p.copies[:0]
}

// Name implements [gfx.Pass].
func (*Pass) Name() string { return "screenui" }

// OwnTargets implements [gfx.TargetPass].
func (*Pass) OwnTargets() bool { return true }

// Encode implements [gfx.Pass].
func (p *Pass) Encode(ctx *gfx.PassContext) error {
	if ctx.ViewIndex != p.View || ctx.Width == 0 || ctx.Height == 0 {
		return nil
	}
	levels, draws := 0, false
	for i := range p.layers[:p.shown] {
		draws = draws || p.layers[i].opacity > 0
		for j := range p.layers[i].panes {
			levels, draws = max(levels, p.layers[i].panes[j].level()+1), true
		}
	}
	if !draws {
		return nil
	}
	p.frame++
	for k, g := range p.groups { // such as those of a window of another size
		if g.used+1 < p.frame {
			p.r.Defer(g.id.Resource())
			delete(p.groups, k)
		}
	}
	if err := errors.Join(p.targets(ctx.Width, ctx.Height, levels), p.uniforms()); err != nil {
		return err
	}
	if ctx.ColorLoad == gfx.LoadClear { // nothing has drawn
		ctx.Cmds.BeginPass(gfx.RenderPassDesc{Label: "screenui.clear", Color: gfx.ColorAttachment{Target: p.screen, Load: gfx.LoadClear, Clear: ctx.ClearColor}})
		ctx.Cmds.EndPass()
	} else if err := p.copy(ctx, "screenui.frame", p.screen, ctx.Width, ctx.Height, inKey(ctx.ColorFormat), ctx.Color); err != nil {
		return err
	}
	slot := p.shown
	for i := range p.layers[:p.shown] {
		l := &p.layers[i]
		if err := p.layer(ctx, l, i, slot); err != nil {
			return err
		}
		slot += len(l.panes)
	}
	err := p.copy(ctx, "screenui.out", ctx.Color, ctx.Width, ctx.Height, outKey(ctx.ColorFormat), p.screen)
	ctx.ColorLoad = gfx.LoadKeep
	return err
}

// layer draws the panes, whose uniforms are from slot on, and the picture.
func (p *Pass) layer(ctx *gfx.PassContext, l *layer, index, slot int) error {
	if l.opacity <= 0 && len(l.panes) == 0 {
		return nil
	}
	levels := 0
	for i := range l.panes {
		levels = max(levels, l.panes[i].level()+1)
	}
	from, key := p.screen, copyKey(0, screenFormat)
	for i := range levels {
		w, h := levelSize(p.w, i), levelSize(p.h, i)
		if err := p.copy(ctx, "screenui.behind", p.copies[i], w, h, key, from); err != nil {
			return err
		}
		from, key = p.copies[i], fitKey(gfx.BlendOpaque)
	}
	c := ctx.Cmds
	c.BeginPass(gfx.RenderPassDesc{Label: "screenui.layer", Color: gfx.ColorAttachment{Target: p.screen, Load: gfx.LoadKeep}, Width: p.w, Height: p.h})
	defer c.EndPass()
	if len(l.panes) > 0 {
		if err := p.use(ctx, glassKey()); err != nil {
			return err
		}
		for i := range l.panes {
			g, err := p.group(slot+i, p.copies[l.panes[i].level()])
			if err != nil {
				return err
			}
			c.SetBindGroup(0, g)
			c.Draw(4, 1, 0, 0)
		}
	}
	if l.opacity <= 0 {
		return nil
	}
	g, err := p.group(index, l.texture)
	if err != nil {
		return err
	}
	if err := p.use(ctx, fitKey(gfx.BlendPremultiplied)); err != nil {
		return err
	}
	c.SetBindGroup(0, g)
	c.Draw(3, 1, 0, 0)
	return nil
}

func (p *Pass) use(ctx *gfx.PassContext, key gfx.PipelineKey) error {
	pipe, err := ctx.Pipelines.Get(key)
	if err == nil {
		ctx.Cmds.SetPipeline(pipe)
	}
	return err
}

// copy draws a texture on all of another one. The last slot of the uniforms
// has an opacity of 1.
func (p *Pass) copy(ctx *gfx.PassContext, label string, to gfx.TextureID, w, h uint32, key gfx.PipelineKey, from gfx.TextureID) error {
	g, err := p.group(-1, from)
	if err != nil {
		return err
	}
	c := ctx.Cmds
	c.BeginPass(gfx.RenderPassDesc{Label: label, Color: gfx.ColorAttachment{Target: to, Load: gfx.LoadClear}, Width: w, Height: h})
	defer c.EndPass()
	if err := p.use(ctx, key); err != nil {
		return err
	}
	c.SetBindGroup(0, g)
	c.Draw(3, 1, 0, 0)
	return nil
}

func levelSize(v uint32, level int) uint32 { return max(1, (v+1<<level-1)>>level) }

// targets makes the textures for a view of this size, and as many copies as
// the blurs need.
func (p *Pass) targets(w, h uint32, levels int) error {
	if p.w != w || p.h != h {
		p.freeScreens()
		p.w, p.h = w, h
	}
	create := func(label string, level int) (gfx.TextureID, error) {
		return p.r.Device().CreateTexture(&gfx.TextureDesc{Label: label, Width: levelSize(w, level), Height: levelSize(h, level),
			Format: screenFormat, Usage: gfx.TextureRenderTarget | gfx.TextureSampled, Tag: gfx.MemRenderTarget})
	}
	if p.screen == 0 {
		var err error
		if p.screen, err = create("screenui.screen", 0); err != nil {
			return err
		}
	}
	for len(p.copies) < levels {
		t, err := create("screenui.behind", len(p.copies))
		if err != nil {
			return err
		}
		p.copies = append(p.copies, t)
	}
	return nil
}

// uniforms writes the slots: an opacity of 1 for copies, those of the layers,
// and the panes.
func (p *Pass) uniforms() error {
	slots := 1 + p.shown
	for i := range p.layers[:p.shown] {
		slots += len(p.layers[i].panes)
	}
	if slots > p.size {
		size := max(slots, 2*p.size, 8)
		buf, err := p.r.Device().CreateBuffer(&gfx.BufferDesc{Label: "screenui.uniforms", Size: uint64(size * UniformSize),
			Usage: gfx.BufferUniform | gfx.BufferCopyDst, Tag: gfx.MemUniform})
		if err != nil {
			return err
		}
		p.r.Defer(p.buf.Resource())
		for k, g := range p.groups {
			p.r.Defer(g.id.Resource())
			delete(p.groups, k)
		}
		p.buf, p.size = buf, size
	}
	p.data = append(p.data[:0], make([]byte, slots*UniformSize)...)
	binary.LittleEndian.PutUint32(p.data, math.Float32bits(1))
	slot := 1 + p.shown
	for i := range p.layers[:p.shown] {
		l := &p.layers[i]
		binary.LittleEndian.PutUint32(p.data[(1+i)*UniformSize:], math.Float32bits(l.opacity))
		for j := range l.panes {
			copy(p.data[slot*UniformSize:], l.panes[j].Uniforms)
			slot++
		}
	}
	return p.r.Device().WriteBuffer(p.buf, 0, p.data)
}

// group binds a slot and a texture. Slot 0 is the first layer.
func (p *Pass) group(slot int, t gfx.TextureID) (gfx.BindGroupID, error) {
	k := binding{slot + 1, t}
	g, ok := p.groups[k]
	if !ok {
		id, err := p.r.Device().CreateBindGroup(&gfx.BindGroupDesc{Label: "screenui", Layout: p.layout, Entries: []gfx.BindGroupEntry{
			{Binding: 0, Buffer: p.buf, Offset: uint64(k.slot * UniformSize), Size: UniformSize}, {Binding: 1, Texture: t}, {Binding: 2, Sampler: p.sampler},
		}})
		if err != nil {
			return 0, err
		}
		g.id = id
	}
	g.used = p.frame
	p.groups[k] = g
	return g.id, nil
}
