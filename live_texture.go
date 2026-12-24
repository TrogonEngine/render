package render

import (
	"fmt"

	"github.com/go-gl/mathgl/mgl32"

	"github.com/trogonengine/core/contracts/gfx"
)

const (
	reduceShader = "trogon.reduce"

	// maxLiveSide bounds the side of a live texture, whatever the device takes.
	maxLiveSide = 8192
)

func reduceKey(format gfx.TextureFormat) gfx.PipelineKey {
	return fullscreenKey(reduceShader, 0, format)
}

// gpuMips is a texture whose levels the GPU makes. A texture cannot be read
// while one of its levels is drawn, so half holds the levels from 1 up as
// well, and each side is made from the other.
type gpuMips struct {
	color, half gfx.TextureID
	format      gfx.TextureFormat
	w, h        uint32
	steps       []reduceStep
	fill        reduceStep // draws level 0 from src
	src         gfx.TextureID
	part        mgl32.Vec4 // what fill's uniform was written for
}

type reduceStep struct {
	uniform gfx.BufferID
	group   gfx.BindGroupID
	target  gfx.TextureID
	mip     uint32
	w, h    uint32
}

// reduction maps an output of w by h pixels to the part (in texels) of a
// texture of tw by th.
func reduction(w, h uint32, partW, partH, tw, th float32, mip uint32) gpuReduceStep {
	s := gpuReduceStep{Scale: mgl32.Vec4{partW / tw / float32(w), partH / th / float32(h)},
		Bounds: mgl32.Vec4{(partW - .5) / tw, (partH - .5) / th, float32(mip)}}
	// Bilinear taps cover one texel each. Spread four to fill the pixel.
	s.Scale[2] = max(0, partW/float32(w)-1) / 2 / tw
	s.Scale[3] = max(0, partH/float32(h)-1) / 2 / th
	return s
}

func (r *Renderer) reduceStep(label string, src gfx.TextureID, step *reduceStep) error {
	var err error
	if step.uniform == 0 {
		if step.uniform, err = r.dev.CreateBuffer(&gfx.BufferDesc{Label: label, Size: gpuReduceStepSize,
			Usage: gfx.BufferUniform | gfx.BufferCopyDst, Tag: gfx.MemUniform}); err != nil {
			return err
		}
	}
	b := reducePassBindings{Reduce: step.uniform, ReduceSrc: src, ReduceSampler: r.shared.clampSampler}
	step.group, err = r.dev.CreateBindGroup(&gfx.BindGroupDesc{Label: label, Layout: r.lay.reducePass, Entries: b.entries()})
	return err
}

func (r *Renderer) writeReduction(step *reduceStep, g gpuReduceStep) error {
	var data [gpuReduceStepSize]byte
	g.Encode(data[:])
	return r.dev.WriteBuffer(step.uniform, 0, data[:])
}

func (m *gpuMips) create(r *Renderer, label string, w, h uint32, format gfx.TextureFormat, tag gfx.MemoryTag) (err error) {
	*m = gpuMips{format: format, w: w, h: h}
	defer func() {
		if err != nil {
			m.free(r)
		}
	}()
	levels := gfx.MipCount(w, h)
	usage := gfx.TextureRenderTarget | gfx.TextureSampled | gfx.TextureCopyDst | gfx.TextureCopySrc
	full := gfx.TextureDesc{Label: label, Width: w, Height: h, Format: format, Usage: usage, MipLevels: levels, Tag: tag}
	hw, hh := gfx.MipSize(w, h, 1)
	side := gfx.TextureDesc{Label: label + ".levels", Width: hw, Height: hh, Format: format,
		Usage: gfx.TextureRenderTarget | gfx.TextureSampled, MipLevels: max(levels, 2) - 1, Tag: tag}
	need := full.Bytes()
	if levels > 1 {
		need += side.Bytes()
	}
	if need > r.StreamingHeadroom() {
		return fmt.Errorf("render: texture %q of %dx%d does not fit the VRAM budget", label, w, h)
	}
	if m.color, err = r.dev.CreateTexture(&full); err != nil {
		return err
	}
	if levels == 1 {
		return nil
	}
	if m.half, err = r.dev.CreateTexture(&side); err != nil {
		return err
	}
	for i := uint32(1); i < levels; i++ {
		lw, lh := gfx.MipSize(w, h, i)
		pw, ph := gfx.MipSize(w, h, i-1)
		down := reduceStep{target: m.half, mip: i - 1, w: lw, h: lh}
		m.steps = append(m.steps, down)
		if err = r.reduceStep(label, m.color, &m.steps[len(m.steps)-1]); err != nil {
			return err
		}
		if err = r.writeReduction(&m.steps[len(m.steps)-1], reduction(lw, lh, float32(pw), float32(ph), float32(pw), float32(ph), i-1)); err != nil {
			return err
		}
		m.steps = append(m.steps, reduceStep{target: m.color, mip: i, w: lw, h: lh})
		if err = r.reduceStep(label, m.half, &m.steps[len(m.steps)-1]); err != nil {
			return err
		}
		if err = r.writeReduction(&m.steps[len(m.steps)-1], reduction(lw, lh, float32(lw), float32(lh), float32(lw), float32(lh), i-1)); err != nil {
			return err
		}
	}
	r.cache.Request(reduceKey(format))
	return nil
}

func (m *gpuMips) free(r *Renderer) {
	for _, s := range append(m.steps, m.fill) {
		r.Defer(s.group.Resource())
		r.Defer(s.uniform.Resource())
	}
	r.Defer(m.half.Resource())
	r.Defer(m.color.Resource())
	*m = gpuMips{}
}

// draw records the passes that make the levels, after level 0 when src is
// not zero: from the top left w by h texels of src, tw by th texels large.
// It reports false while the pipeline is being built.
func (m *gpuMips) draw(r *Renderer, src gfx.TextureID, w, h, tw, th uint32) (bool, error) {
	pipe, ok, failed := r.optional(reduceKey(m.format))
	if failed {
		return false, errBuiltinFailed
	}
	if !ok {
		return false, nil
	}
	pass := func(s *reduceStep) {
		c := &r.cmds
		c.BeginPass(gfx.RenderPassDesc{Label: "reduce", Color: gfx.ColorAttachment{Target: s.target, Mip: s.mip}, Width: s.w, Height: s.h})
		c.SetPipeline(pipe)
		c.SetBindGroup(groupReducePass, s.group)
		c.Draw(3, 1, 0, 0)
		c.EndPass()
	}
	if src != 0 {
		if m.src != src {
			r.Defer(m.fill.group.Resource())
			m.fill.group, m.src = 0, 0
			m.fill.target, m.fill.w, m.fill.h = m.color, m.w, m.h
			if err := r.reduceStep("reduce.fill", src, &m.fill); err != nil {
				return false, err
			}
			m.src, m.part = src, mgl32.Vec4{}
		}
		part := mgl32.Vec4{float32(w), float32(h), float32(tw), float32(th)}
		if m.part != part {
			if err := r.writeReduction(&m.fill, reduction(m.w, m.h, part[0], part[1], part[2], part[3], 0)); err != nil {
				return false, err
			}
			m.part = part
		}
		pass(&m.fill)
	}
	for i := range m.steps {
		pass(&m.steps[i])
	}
	return true, nil
}

// liveTexture is a texture that changes while the program runs: the picture
// of a view, or pixels the program writes.
type liveTexture struct {
	chain gpuMips
	view  bool
	label string

	// A view's.
	age   float32 // seconds since its picture was due
	drawn bool

	stale bool // the levels are older than level 0
}

type liveTextures struct {
	list  map[gfx.TextureID]*liveTexture
	stale []gfx.TextureID // to make the levels of, in the next frame
}

var (
	_ gfx.ViewTextures    = (*Renderer)(nil)
	_ gfx.DynamicTextures = (*Renderer)(nil)
)

// CreateViewTexture implements [gfx.ViewTextures].
func (r *Renderer) CreateViewTexture(label string, width, height uint32) (gfx.TextureID, error) {
	if !r.builtins {
		return 0, fmt.Errorf("render: view textures need the built-in passes: %w", gfx.ErrUnsupported)
	}
	id, err := r.createLive(label, width, height, true)
	if err == nil {
		r.cache.Request(r.tonemapKey(gfx.FormatRGBA8UnormSRGB))
	}
	return id, err
}

// CreateDynamicTexture implements [gfx.DynamicTextures].
func (r *Renderer) CreateDynamicTexture(label string, width, height uint32) (gfx.TextureID, error) {
	return r.createLive(label, width, height, false)
}

func (r *Renderer) createLive(label string, w, h uint32, view bool) (gfx.TextureID, error) {
	if r.closed {
		return 0, gfx.ErrClosed
	}
	if r.inFrame {
		return 0, fmt.Errorf("render: texture %q made inside a frame", label)
	}
	limit := uint64(maxLiveSide)
	if m := r.limits.MaxTextureDimension2D; m > 0 {
		limit = min(limit, m)
	}
	if w == 0 || h == 0 || uint64(max(w, h)) > limit {
		return 0, fmt.Errorf("render: texture %q is %dx%d, want 1 to %d", label, w, h, limit)
	}
	t := &liveTexture{view: view, label: label}
	if err := t.chain.create(r, label, w, h, gfx.FormatRGBA8UnormSRGB, gfx.MemTexture); err != nil {
		return 0, err
	}
	id := t.chain.color
	if r.live.list == nil {
		r.live.list = make(map[gfx.TextureID]*liveTexture)
	}
	// Textures start out undefined on some backends.
	black := make([]byte, uint64(w)*uint64(h)*4)
	for i := 3; i < len(black); i += 4 {
		black[i] = 255
	}
	if err := r.dev.WriteTexture(id, 0, 0, black); err != nil {
		t.chain.free(r)
		return 0, err
	}
	r.live.list[id] = t
	r.textures[id] = gfx.FormatRGBA8UnormSRGB
	r.live.touch(id, t)
	return id, nil
}

func (l *liveTextures) touch(id gfx.TextureID, t *liveTexture) {
	if !t.stale {
		t.stale = true
		l.stale = append(l.stale, id)
	}
}

// WriteDynamicTexture implements [gfx.DynamicTextures].
func (r *Renderer) WriteDynamicTexture(id gfx.TextureID, rgba []byte) error {
	if r.closed {
		return gfx.ErrClosed
	}
	t := r.live.list[id]
	if t == nil || t.view {
		return fmt.Errorf("%w: dynamic texture %x", gfx.ErrInvalidHandle, uint64(id))
	}
	if want := uint64(t.chain.w) * uint64(t.chain.h) * 4; uint64(len(rgba)) != want {
		return fmt.Errorf("render: texture %q got %d bytes, want %d", t.label, len(rgba), want)
	}
	if err := r.dev.WriteTexture(id, 0, 0, rgba); err != nil {
		return err
	}
	r.live.touch(id, t)
	r.viewCache.valid = false // the picture changes, the scene does not
	return nil
}

// prepare makes the levels of the textures written since the last frame.
func (l *liveTextures) prepare(r *Renderer) error {
	n := 0
	for _, id := range l.stale {
		t := l.list[id]
		if t == nil {
			continue
		}
		done, err := t.chain.draw(r, 0, 0, 0, 0, 0)
		if err != nil {
			return err
		}
		t.stale = !done
		if t.stale {
			l.stale[n] = id
			n++
		}
	}
	l.stale = l.stale[:n]
	return nil
}

// forget drops what belongs to a destroyed texture. The texture itself is
// its owner's to release.
func (l *liveTextures) forget(r *Renderer, id gfx.TextureID) {
	if t := l.list[id]; t != nil {
		t.chain.color = 0
		t.chain.free(r)
		delete(l.list, id)
	}
}

func (l *liveTextures) free(r *Renderer) {
	for id := range l.list {
		l.forget(r, id)
	}
	l.stale = nil
}

// due reports whether a view of the texture is drawn this frame.
func (t *liveTexture) due(interval, elapsed float32) bool {
	t.age += max(elapsed, 0)
	if t.drawn && interval > 0 && t.age < interval*(1-1e-4) {
		return false
	}
	if t.age -= interval; !(t.age > 0 && t.age < interval) {
		t.age = 0 // late: do not catch up
	}
	return true
}

// show copies the view just encoded into its texture.
func (r *Renderer) showView(v *gfx.View, t *viewTargets) error {
	l := r.live.list[v.Texture]
	if l == nil {
		return nil
	}
	done, err := l.chain.draw(r, t.out, t.nativeW, t.nativeH, t.nativeBW, t.nativeBH)
	l.drawn = l.drawn || done
	return err
}
