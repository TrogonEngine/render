package render

import (
	"encoding/binary"
	"errors"
	"fmt"
	"math"
	"slices"

	"github.com/go-gl/mathgl/mgl32"
	"github.com/trogonengine/core/contracts/gfx"
)

type feedbackDevice interface {
	SubmitFeedback(*gfx.CommandList, gfx.BufferID, uint64) (gfx.SubmissionIndex, func([]byte) (bool, error), error)
}

// PageBound is a conservative object-space sphere enclosing a patch and
// all its finer descendants. Error is the geometric deviation in metres.
type PageBound struct {
	Center        mgl32.Vec3
	Radius, Error float32
}

// PageFeedback retains immutable page bounds and one pending GPU request.
// The host receives only projected error values, never the depth buffer.
type PageFeedback struct {
	r                     *Renderer
	input, output, models gfx.BufferID
	placements            []PageModel
	packed                []byte
	groups                []feedbackGroup
	cmd                   gfx.CommandList
	data                  []byte
	poll                  func([]byte) (bool, error)
	idx                   gfx.SubmissionIndex
	frame                 uint64
	last                  []feedbackKey
	keys                  []feedbackKey
}

type feedbackKey struct {
	revision      uint64
	view, proj    mgl32.Mat4
	width, height uint32
	count         int
	slot          int
}

type feedbackGroup struct {
	hzb   gfx.BufferID
	group gfx.BindGroupID
}

type feedbackPipeline struct {
	depthRevision uint64
	scene         gfx.FramePacket
	layout        gfx.BindGroupLayoutID
	first, merge  gfx.PipelineID
	streams       map[*PageFeedback]bool
}

func (s *feedbackPipeline) free(r *Renderer) {
	for f := range s.streams {
		_ = f.Close()
	}
	r.Defer(s.first.Resource())
	r.Defer(s.merge.Resource())
	r.Defer(s.layout.Resource())
	*s = feedbackPipeline{}
}

// NewPageFeedback creates a GPU depth and screen error query for an
// object-space hierarchy. It needs desktop compute, asynchronous readback
// and the built-in depth prepass.
func (r *Renderer) NewPageFeedback(pages []PageBound) (*PageFeedback, error) {
	if err := r.optionAllowed("geometry feedback"); err != nil {
		return nil, err
	}
	n := uint64(len(pages))
	if n == 0 {
		return nil, fmt.Errorf("render: empty feedback source")
	}
	if _, ok := r.dev.(feedbackDevice); !ok || !r.dev.Caps().Backend.DesktopCompute() || !r.builtins || n*32 > r.cullLimit() ||
		(n+63)/64 > r.limits.MaxComputeWorkgroupsPerDimension || r.limits.MaxStorageBuffersPerShaderStage < 4 ||
		r.checkWorkgroup("page feedback", 64, 1) != nil {
		return nil, gfx.ErrUnsupported
	}
	raw := make([]byte, 32*n)
	for i, p := range pages {
		if !finite(p.Center[0], p.Center[1], p.Center[2], p.Radius, p.Error) || p.Radius < 0 || p.Error < 0 {
			return nil, fmt.Errorf("render: invalid page bound %d", i)
		}
		putFloats(raw[i*32:], []float32{p.Center[0], p.Center[1], p.Center[2], p.Radius, p.Error})
	}
	if err := r.ensurePyramidPipeline(); err != nil {
		return nil, err
	}
	s := &r.feedback
	if s.first == 0 {
		desc := layoutPageRequestCompute()
		var err error
		if s.layout, err = r.dev.CreateBindGroupLayout(&desc); err != nil {
			return nil, err
		}
		if err = r.computePipelines("page_request.wgsl", "geometry.feedback", []gfx.BindGroupLayoutID{r.lay.frame, s.layout}, map[string]*gfx.PipelineID{"cs_first": &s.first, "cs_merge": &s.merge}); err != nil {
			s.free(r)
			return nil, err
		}
		s.streams = make(map[*PageFeedback]bool)
	}
	f := &PageFeedback{r: r, data: make([]byte, n*4), frame: r.stats.Frames}
	var err error
	f.input, err = r.dev.CreateBuffer(&gfx.BufferDesc{Label: "geometry.bounds", Size: n * 32, Usage: gfx.BufferStorage | gfx.BufferCopyDst, Tag: gfx.MemMesh})
	if err == nil {
		err = r.dev.WriteBuffer(f.input, 0, raw)
	}
	if err == nil {
		f.output, err = r.dev.CreateBuffer(&gfx.BufferDesc{Label: "geometry.request", Size: n * 4, Usage: gfx.BufferStorage | gfx.BufferCopySrc, Tag: gfx.MemMesh})
	}
	if err != nil {
		_ = f.Close()
		return nil, err
	}
	s.streams[f] = true
	return f, nil
}

// Poll collects a completed request and schedules a new one against the
// last submitted opaque depth. All active views contribute to one list.
// If the device is busy the caller's previous results remain untouched.
func (f *PageFeedback) Poll(dst []float32, models []PageModel) (bool, error) {
	r := f.r
	if r == nil || r.closed {
		return false, gfx.ErrClosed
	}
	if r.inFrame || len(dst) != len(f.data)/4 {
		return false, fmt.Errorf("render: invalid feedback request")
	}
	fresh := false
	if f.poll != nil {
		done, err := f.poll(f.data)
		if !done {
			return false, nil
		}
		f.poll = nil
		if err != nil {
			f.last = nil
			return false, err
		}
		for i := range dst {
			dst[i] = math.Float32frombits(binary.LittleEndian.Uint32(f.data[i*4:]))
		}
		fresh = true
	}
	if !r.drawn || r.lastIncomp || f.frame == r.stats.Frames {
		return fresh, nil
	}
	f.keys = f.keys[:0]
	stable := true
	for i := range r.views {
		t := &r.views[i]
		if t.feedbackFrame == r.stats.Frames && t.depth != 0 && t.w != 0 && t.h != 0 {
			f.keys = append(f.keys, t.feedbackKey)
			stable = stable && t.feedbackKey.revision != 0
		}
	}
	if !slices.Equal(f.placements, models) || f.models == 0 {
		if err := f.setModels(models); err != nil {
			return fresh, err
		}
	}
	if stable && slices.Equal(f.last, f.keys) {
		f.frame = r.stats.Frames
		return fresh, nil
	}
	f.cmd.Reset()
	first := true
	for i := range r.views {
		t := &r.views[i]
		if t.feedbackFrame != r.stats.Frames || t.depth == 0 || t.w == 0 || t.h == 0 {
			continue
		}
		if err := f.view(i, t, first); err != nil {
			return fresh, err
		}
		first = false
	}
	if first {
		return fresh, nil
	}
	idx, poll, err := r.dev.(feedbackDevice).SubmitFeedback(&f.cmd, f.output, uint64(len(f.data)))
	if idx != 0 {
		r.last = idx
	}
	if err != nil {
		return fresh, err
	}
	for i := range r.views {
		t := &r.views[i]
		if t.feedbackFrame == r.stats.Frames {
			t.occ.feedbackFrame = r.stats.Frames
		}
	}
	f.last = append(f.last[:0], f.keys...)
	f.idx, f.poll, f.frame = idx, poll, r.stats.Frames
	return fresh, nil
}

func (f *PageFeedback) view(i int, t *viewTargets, first bool) error {
	r := f.r
	// Streaming can use the depth pyramid even when there are no meshlets.
	// Check the allocation bucket and dispatch before recording any levels.
	if max(t.bw, t.bh) > 1<<maxHzbLevels || (uint64(max(t.w, t.h))+15)/16 > r.limits.MaxComputeWorkgroupsPerDimension {
		return gfx.ErrUnsupported
	}
	if n, _ := pyramidSize(t.bw, t.bh); n > r.cullLimit() {
		return gfx.ErrUnsupported
	}
	if err := r.occlusionPyramid(t); err != nil {
		return err
	}
	o := &t.occ
	if o.feedbackFrame != r.stats.Frames {
		info := gpuHzbInfo{Size: mgl32.Vec4{float32(t.w), float32(t.h)}}
		for j, l := range o.levels {
			info.Levels[j] = [4]uint32{l[0], l[1], l[2]}
		}
		info.Params[0] = uint32(len(o.levels))
		o.data = append(o.data[:0], make([]byte, gpuHzbInfoSize)...)
		info.Encode(o.data)
		if err := r.dev.WriteBuffer(o.info, 0, o.data); err != nil {
			return err
		}
		r.encodePyramid(&f.cmd, t.frameGroup, o)
	}
	for len(f.groups) <= i {
		f.groups = append(f.groups, feedbackGroup{})
	}
	g := &f.groups[i]
	if g.hzb != o.hzb {
		b := pageRequestComputeBindings{OccHzb: o.hzb, OccInfo: o.info, PageBounds: f.input, PageRequests: f.output, PageModels: f.models}
		group, err := r.dev.CreateBindGroup(&gfx.BindGroupDesc{Label: "geometry.feedback", Layout: r.feedback.layout, Entries: b.entries()})
		if err != nil {
			return err
		}
		r.Defer(g.group.Resource())
		g.hzb, g.group = o.hzb, group
	}
	pipe := r.feedback.merge
	if first {
		pipe = r.feedback.first
	}
	f.cmd.BeginCompute()
	f.cmd.SetPipeline(pipe)
	f.cmd.SetBindGroup(0, t.frameGroup)
	f.cmd.SetBindGroup(1, g.group)
	f.cmd.Dispatch(uint32((len(f.data)/4+63)/64), 1, 1)
	f.cmd.EndPass()
	return nil
}

// Close retires the buffers. Only closing a stream with pending feedback
// may require waiting for the queue.
func (f *PageFeedback) Close() error {
	r := f.r
	if r == nil {
		return nil
	}
	var err error
	if f.poll != nil {
		err = r.dev.Wait(f.idx)
		_, e := f.poll(nil)
		err = errors.Join(err, e)
	}
	delete(r.feedback.streams, f)
	if len(r.feedback.streams) == 0 {
		r.feedback.scene = gfx.FramePacket{}
	}
	for _, g := range f.groups {
		r.Defer(g.group.Resource())
	}
	r.Defer(f.models.Resource())
	r.Defer(f.input.Resource())
	r.Defer(f.output.Resource())
	*f = PageFeedback{}
	return err
}

// Pending reports whether the outstanding request still needs polling.
func (f *PageFeedback) Pending() bool { return f.poll != nil }

// PageModel places a shared hierarchy. MotionRadius bounds extra world-space
// displacement from animation or vertex shaders over the whole clip.
type PageModel struct {
	Transform    mgl32.Mat4
	MotionRadius float32
}

// PageModel returns the transform and displacement bound for an instance.
// Additional deformation is supplied in local units. Wind is in metres.
func (r *Renderer) PageModel(in gfx.Instance, displacement float32) PageModel {
	radius := displacement * maxScale(in.Transform)
	if mat, ok := r.material(in.Material); ok {
		radius += mat.margin
	}
	return PageModel{in.Transform, radius}
}

func (f *PageFeedback) setModels(models []PageModel) error {
	r := f.r
	size := uint64(len(models)) * 80
	if size == 0 || size > r.cullLimit() {
		return gfx.ErrUnsupported
	}
	f.packed = append(f.packed[:0], make([]byte, size)...)
	for i, m := range models {
		scale := maxScale(m.Transform)
		if !finite(m.Transform[:]...) || !finite(scale, m.MotionRadius) || m.MotionRadius < 0 {
			return fmt.Errorf("render: invalid placement %d", i)
		}
		putFloats(f.packed[i*80:], m.Transform[:])
		putFloats(f.packed[i*80+64:], []float32{scale, m.MotionRadius})
	}
	if f.models == 0 || len(f.placements) != len(models) {
		buf, err := r.dev.CreateBuffer(&gfx.BufferDesc{Label: "geometry.models", Size: size, Usage: gfx.BufferStorage | gfx.BufferCopyDst, Tag: gfx.MemInstance})
		if err != nil {
			return err
		}
		for _, g := range f.groups {
			r.Defer(g.group.Resource())
		}
		f.groups = f.groups[:0]
		r.Defer(f.models.Resource())
		f.models = buf
	}
	f.last = nil
	if err := r.dev.WriteBuffer(f.models, 0, f.packed); err != nil {
		f.placements = nil
		return err
	}
	f.placements = append(f.placements[:0], models...)
	return nil
}

// Track changes that affect opaque depth once for all page streams. In
// particular, two detail swaps can leave the instance count unchanged.
func (s *feedbackPipeline) observe(p *gfx.FramePacket, animated bool) {
	prev := &s.scene
	changed := s.depthRevision == 0 || animated || prev.Revision != p.Revision || prev.Environment.Wind != p.Environment.Wind
	if !slices.Equal(prev.Instances, p.Instances) {
		prev.Instances = append(prev.Instances[:0], p.Instances...)
		changed = true
	}
	if !slices.Equal(prev.Palettes, p.Palettes) || !slices.Equal(prev.Joints, p.Joints) || !slices.Equal(prev.Morphs, p.Morphs) {
		prev.Palettes = append(prev.Palettes[:0], p.Palettes...)
		prev.Joints = append(prev.Joints[:0], p.Joints...)
		prev.Morphs = append(prev.Morphs[:0], p.Morphs...)
		changed = true
	}
	if len(p.Plays) != 0 && prev.PlaySeconds != p.PlaySeconds || !slices.Equal(prev.Plays, p.Plays) {
		prev.Plays, prev.PlaySeconds = append(prev.Plays[:0], p.Plays...), p.PlaySeconds
		changed = true
	}
	if changed {
		prev.Revision = p.Revision
		prev.Environment.Wind = p.Environment.Wind
		s.depthRevision++
	}
}
