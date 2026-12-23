package render

import (
	"encoding/binary"
	"fmt"
	"math"
	"slices"
	"uuid"

	"github.com/go-gl/mathgl/mgl32"

	"github.com/trogonengine/core/contracts/gfx"
)

// passOutline follows tone mapping and precedes world panels and the UI.
const passOutline gfx.PassOrder = 390

// MaxOutlineWidth is the widest outline in output pixels. Every pixel near
// an outlined object searches a square of this radius.
const MaxOutlineWidth = 8

// Outline is a line around the visible shape of one or more entities.
type Outline struct {
	// Entities are the objects inside the line, by [gfx.Instance.Entity].
	// They share one silhouette: no line separates the parts of a
	// character or a group. Later outlines win where an entity repeats.
	Entities []uuid.UUID
	// Color is linear RGB and opacity. It is drawn after tone mapping, so
	// exposure, fog and grading leave it unchanged.
	Color mgl32.Vec4
	// Width is in output pixels, up to [MaxOutlineWidth].
	Width float32
	// Hidden is the share of the opacity kept where opaque or masked
	// geometry covers the object: 0 hides the line there, 1 shows it
	// through walls.
	Hidden float32
}

func (o *Outline) validate() error {
	for _, v := range o.Color {
		if !finite(v) || v < 0 {
			return fmt.Errorf("render: invalid outline color %v", o.Color)
		}
	}
	if o.Color[3] > 1 || !(o.Hidden >= 0 && o.Hidden <= 1) {
		return fmt.Errorf("render: outline opacity %g and hidden share %g must be from 0 to 1", o.Color[3], o.Hidden)
	}
	if !(o.Width > 0 && o.Width <= MaxOutlineWidth) {
		return fmt.Errorf("render: outline width %g is outside (0, %d]", o.Width, MaxOutlineWidth)
	}
	if slices.Contains(o.Entities, uuid.UUID{}) {
		return fmt.Errorf("render: an outline cannot name the zero entity")
	}
	return nil
}

func (o *Outline) equal(b *Outline) bool {
	return o.Color == b.Color && o.Width == b.Width && o.Hidden == b.Hidden && slices.Equal(o.Entities, b.Entities)
}

type outlineState struct {
	registered bool
	list       []Outline
	groups     map[uuid.UUID]uint32 // one-based index in list
	radius     uint32

	// This frame's instances, shared by its views.
	ready         bool
	first, count  int      // the packet range that holds every outlined instance
	marks         []uint32 // group per instance of the range
	data          []byte
	marksB, looks gfx.BufferID
	marksCap      int
	looksCap      int
	looksOld      bool // list changed since the upload
}

type outlineTargets struct {
	ids, depth gfx.TextureID
	w, h       uint32
	view       gfx.BufferID
	group      gfx.BindGroupID
	marks      gfx.BufferID // what group was made with
	looks      gfx.BufferID
	scene      gfx.TextureID
}

func (o *outlineTargets) release(r *Renderer) {
	for _, id := range []gfx.Resource{o.group.Resource(), o.view.Resource(), o.ids.Resource(), o.depth.Resource()} {
		r.Defer(id)
	}
	*o = outlineTargets{}
}

// SetOutlines replaces the outlined objects in every view, starting with the
// next frame. The renderer copies the list. Call it between frames, only
// when the selection changes or every frame. An empty list removes all
// outlines and their targets. It needs the built-in passes.
func (r *Renderer) SetOutlines(list []Outline) error {
	if r.closed {
		return gfx.ErrClosed
	}
	if r.inFrame || !r.builtins {
		return fmt.Errorf("render: outlines require built-in passes between frames: %w", gfx.ErrUnsupported)
	}
	for i := range list {
		if err := list[i].validate(); err != nil {
			return err
		}
	}
	s := &r.outlines
	if slices.EqualFunc(s.list, list, func(a, b Outline) bool { return a.equal(&b) }) {
		return nil
	}
	if !s.registered {
		if err := r.passes.add(passOutline, outlinePass{r}); err != nil {
			return err
		}
		s.registered = true
	}
	s.list = s.list[:0]
	s.groups = make(map[uuid.UUID]uint32)
	var width float32
	for _, o := range list {
		o.Entities = slices.Clone(o.Entities)
		s.list = append(s.list, o)
		width = max(width, o.Width)
		for _, e := range o.Entities {
			s.groups[e] = uint32(len(s.list))
		}
	}
	s.radius = uint32(math.Ceil(float64(width)))
	s.looksOld = true
	if len(s.groups) == 0 {
		for i := range r.views {
			r.views[i].outline.release(r)
		}
		s.release(r)
	}
	r.viewCache.valid = false
	return nil
}

func (s *outlineState) release(r *Renderer) {
	r.Defer(s.marksB.Resource())
	r.Defer(s.looks.Resource())
	s.marksB, s.looks, s.marksCap, s.looksCap, s.looksOld = 0, 0, 0, 0, true
}

// storage returns id, or a larger buffer when n bytes do not fit in it.
func (s *outlineState) storage(r *Renderer, label string, id *gfx.BufferID, size *int, n int) error {
	if n <= *size {
		return nil
	}
	want := max(n, 2**size, 256)
	b, err := r.dev.CreateBuffer(&gfx.BufferDesc{Label: label, Size: uint64(want), Usage: gfx.BufferStorage | gfx.BufferCopyDst, Tag: gfx.MemInstance})
	if err != nil {
		return err
	}
	r.Defer(id.Resource())
	*id, *size = b, want
	return nil
}

// prepare finds the packet's outlined instances and uploads their groups.
func (s *outlineState) prepare(r *Renderer, p *gfx.FramePacket) error {
	s.first, s.count, s.marks = 0, 0, s.marks[:0]
	for i := range p.Instances {
		e := p.Instances[i].Entity
		if e == (uuid.UUID{}) {
			continue
		}
		g := s.groups[e]
		if g == 0 {
			continue
		}
		if s.count == 0 {
			s.first = i
		}
		n := i - s.first + 1
		s.marks = slices.Grow(s.marks, n-len(s.marks))
		for len(s.marks) < n-1 {
			s.marks = append(s.marks, 0)
		}
		s.marks = append(s.marks, g)
		s.count = n
	}
	if s.count == 0 {
		s.ready = true
		return nil
	}
	if s.first+s.count > 0xffffff {
		return fmt.Errorf("render: outlines require at most 16777215 instances: %w", gfx.ErrUnsupported)
	}
	if err := s.storage(r, "outline.groups", &s.marksB, &s.marksCap, 4*s.count); err != nil {
		return err
	}
	s.data = s.data[:0]
	for _, g := range s.marks {
		s.data = binary.LittleEndian.AppendUint32(s.data, g)
	}
	if err := r.dev.WriteBuffer(s.marksB, 0, s.data); err != nil {
		return err
	}
	if s.looksOld {
		n := len(s.list) * gpuOutlineStyleSize
		if err := s.storage(r, "outline.styles", &s.looks, &s.looksCap, n); err != nil {
			return err
		}
		s.data = slices.Grow(s.data[:0], n)[:n]
		for i := range s.list {
			o := &s.list[i]
			look := gpuOutlineStyle{Color: o.Color, Shape: mgl32.Vec4{o.Width, o.Hidden}}
			look.Encode(s.data[i*gpuOutlineStyleSize:])
		}
		if err := r.dev.WriteBuffer(s.looks, 0, s.data); err != nil {
			return err
		}
		s.looksOld = false
	}
	s.ready = true
	return nil
}

// marked reports whether packet instance i is outlined.
func (s *outlineState) marked(i int32) bool {
	k := int(i) - s.first
	return k >= 0 && k < s.count && s.marks[k] != 0
}

// rect bounds the pixels of a view that an outline can reach. ok is false
// when every outlined object is outside the view.
func (s *outlineState) rect(r *Renderer, v *gfx.View, w, h uint32) (out mgl32.Vec4, ok bool) {
	lo, hi := mgl32.Vec2{float32(w), float32(h)}, mgl32.Vec2{}
	for k, g := range s.marks {
		if g == 0 {
			continue
		}
		sphere := r.spheres[s.first+k]
		a, b, seen := sphereRect(v, sphere, float32(w), float32(h))
		if !seen {
			continue
		}
		for j := range 2 {
			lo[j], hi[j] = min(lo[j], a[j]), max(hi[j], b[j])
		}
	}
	pad := float32(s.radius + 1)
	out = mgl32.Vec4{max(0, lo[0]-pad), max(0, lo[1]-pad), min(float32(w), hi[0]+pad), min(float32(h), hi[1]+pad)}
	return out, out[0] < out[2] && out[1] < out[3]
}

// sphereRect bounds a world sphere in the view's pixels by projecting the
// corners of its view-space box. A box that reaches the camera plane covers
// the whole view.
func sphereRect(v *gfx.View, sphere mgl32.Vec4, w, h float32) (lo, hi mgl32.Vec2, seen bool) {
	whole := mgl32.Vec2{w, h}
	c, rad := v.View.Mul4x1(sphere.Vec3().Vec4(1)), sphere[3]
	if !finite(c[0], c[1], c[2], rad) {
		return mgl32.Vec2{}, whole, true
	}
	lo, hi = mgl32.Vec2{float32(math.Inf(1)), float32(math.Inf(1))}, mgl32.Vec2{float32(math.Inf(-1)), float32(math.Inf(-1))}
	behind := 0
	for i := range 8 {
		p := c
		for j := range 3 {
			if i>>j&1 == 0 {
				p[j] -= rad
			} else {
				p[j] += rad
			}
		}
		q := v.Proj.Mul4x1(p)
		if q[3] <= 1e-6 {
			behind++
			continue
		}
		x, y := (q[0]/q[3]*.5+.5)*w, (.5-q[1]/q[3]*.5)*h
		lo, hi = mgl32.Vec2{min(lo[0], x), min(lo[1], y)}, mgl32.Vec2{max(hi[0], x), max(hi[1], y)}
	}
	switch behind {
	case 0:
		return lo, hi, hi[0] >= 0 && hi[1] >= 0 && lo[0] <= w && lo[1] <= h
	case 8:
		return lo, hi, false
	}
	return mgl32.Vec2{}, whole, true
}

func outlineKey(out gfx.TextureFormat) gfx.PipelineKey {
	var f uint32
	if out.IsSRGB() || out == hdrFormat {
		f = 1 // LINEAR_OUT
	}
	k := fullscreenKey(outlineShader, f, out)
	k.Blend = gfx.BlendAlpha
	return k
}

type outlinePass struct{ r *Renderer }

func (outlinePass) Name() string     { return "outline" }
func (outlinePass) OwnTargets() bool { return true }

func (p outlinePass) Encode(ctx *gfx.PassContext) error {
	r, t, s := p.r, p.r.cur, &p.r.outlines
	if len(s.groups) == 0 {
		return nil
	}
	if !s.ready {
		if err := s.prepare(r, ctx.Packet); err != nil {
			return err
		}
	}
	if s.count == 0 {
		return nil
	}
	rect, ok := s.rect(r, ctx.View, ctx.Width, ctx.Height)
	if !ok {
		return nil
	}
	pipe, ok, failed := r.readyLater(outlineKey(ctx.ColorFormat))
	if failed {
		return errBuiltinFailed
	}
	if !ok {
		r.stats.SkippedDraws++
		return nil
	}
	if err := t.outline.prepare(r, t); err != nil {
		return err
	}
	o := &t.outline
	view := gpuOutlineView{Rect: rect, Range: [4]uint32{uint32(s.first), uint32(s.count), s.radius}}
	var data [gpuOutlineViewSize]byte
	view.Encode(data[:])
	if err := r.dev.WriteBuffer(o.view, 0, data[:]); err != nil {
		return err
	}

	c := ctx.Cmds
	c.BeginPass(gfx.RenderPassDesc{Label: "outline.objects", Color: gfx.ColorAttachment{Target: o.ids, Load: gfx.LoadClear},
		Width: ctx.Width, Height: ctx.Height, HasDepth: true,
		Depth: gfx.DepthAttachment{Target: o.depth, Load: gfx.LoadClear, Clear: gfx.DepthClearReverseZ}})
	c.SetBindGroup(0, t.frameGroup)
	c.SetBindGroup(1, t.litGroup)
	for _, b := range r.batches {
		if b.shadowOnly {
			continue
		}
		p.drawBatch(b)
	}
	c.EndPass()

	c.BeginPass(gfx.RenderPassDesc{Label: "outline", Color: gfx.ColorAttachment{Target: ctx.Color, Load: ctx.ColorLoad, Clear: ctx.ClearColor},
		Width: ctx.Width, Height: ctx.Height})
	c.SetPipeline(pipe)
	c.SetBindGroup(0, ctx.FrameGroup)
	c.SetBindGroup(1, o.group)
	c.Draw(3, 1, 0, 0)
	c.EndPass()
	ctx.ColorLoad = gfx.LoadKeep
	return nil
}

// readyLater is ready, but builds a missing pipeline in the background. The
// line appears some frames after the first selection instead of stalling one.
func (r *Renderer) readyLater(key gfx.PipelineKey) (id gfx.PipelineID, ok, failed bool) {
	if _, st := r.cache.state(key); st == pipeMissing {
		r.cache.Request(key)
		r.incomplete = true
		return 0, false, false
	}
	return r.ready(key)
}

// drawBatch draws the outlined instances of a batch with the picking
// shader, which writes the index each instance has in the packet.
func (p outlinePass) drawBatch(b batch) {
	r, s, bound := p.r, &p.r.outlines, false
	var msh *mesh
	for j, end := b.first, b.first+b.count; j < end; {
		if !s.marked(r.order[j]) {
			j++
			continue
		}
		start := j
		for j < end && s.marked(r.order[j]) {
			j++
		}
		if !bound {
			m, found, ok := r.batchObjects(b)
			if !ok {
				return
			}
			key := r.pickKey(m, found, b)
			if b.mirrored {
				key = mirrorKey(key)
			}
			pipe, ok, _ := r.readyLater(key)
			if !ok {
				r.stats.SkippedDraws++
				return
			}
			r.cmds.SetPipeline(pipe)
			r.cmds.SetBindGroup(2, m.group)
			msh, bound = found, true
		}
		r.drawCameraRun(b, msh, start, j-start)
	}
}

func (o *outlineTargets) prepare(r *Renderer, t *viewTargets) error {
	s := &r.outlines
	if o.ids != 0 && (o.w != t.nativeBW || o.h != t.nativeBH) {
		o.release(r)
	}
	var err error
	if o.view == 0 {
		if o.view, err = r.dev.CreateBuffer(&gfx.BufferDesc{Label: "outline.view", Size: gpuOutlineViewSize, Usage: gfx.BufferUniform | gfx.BufferCopyDst, Tag: gfx.MemUniform}); err != nil {
			return err
		}
	}
	for _, e := range []struct {
		id     *gfx.TextureID
		label  string
		format gfx.TextureFormat
	}{{&o.ids, "outline.ids", gfx.FormatRGBA8Unorm}, {&o.depth, "outline.depth", gfx.DepthFormatDefault}} {
		if *e.id != 0 {
			continue
		}
		if *e.id, err = r.dev.CreateTexture(&gfx.TextureDesc{Label: e.label, Width: t.nativeBW, Height: t.nativeBH, Format: e.format,
			Usage: gfx.TextureRenderTarget | gfx.TextureSampled, Tag: gfx.MemRenderTarget}); err != nil {
			return err
		}
	}
	o.w, o.h = t.nativeBW, t.nativeBH
	if o.group != 0 && o.marks == s.marksB && o.looks == s.looks && o.scene == t.depth {
		return nil
	}
	b := outlinePassBindings{OutlineIds: o.ids, OutlineDepth: o.depth, OutlineScene: t.depth,
		OutlineView: o.view, OutlineGroups: s.marksB, OutlineStyles: s.looks}
	group, err := r.dev.CreateBindGroup(&gfx.BindGroupDesc{Label: "outline", Layout: r.lay.outlinePass, Entries: b.entries()})
	if err != nil {
		return err
	}
	r.Defer(o.group.Resource())
	o.group, o.marks, o.looks, o.scene = group, s.marksB, s.looks, t.depth
	return nil
}
