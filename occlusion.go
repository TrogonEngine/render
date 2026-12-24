package render

import (
	"encoding/binary"
	"fmt"
	"math"

	"github.com/go-gl/mathgl/mgl32"

	"github.com/trogonengine/core/contracts/gfx"
)

// Occlusion culling (decision 0018) runs in two phases a view, as the
// comment of shaders/cull.wgsl describes: the meshlets the view drew last
// frame first, then a depth pyramid of their depth, then every meshlet
// against it. Nothing is drawn that the pyramid does not hide, so a
// meshlet that comes into view is drawn the frame it does; the first
// phase only makes the pyramid useful.

// maxHzbLevels bounds the pyramid's levels (HzbInfo.levels): enough for a
// view of 65536 pixels a side.
const maxHzbLevels = 16

// occlusionTargets are a view's occlusion-culling objects.
type occlusionTargets struct {
	feedbackFrame uint64
	bw, bh        uint32       // the targets' size the pyramid's objects are for
	w, h          uint32       // the view size its levels are for
	levels        [][3]uint32  // first texel, width, height
	hzb           gfx.BufferID // the pyramid's texels
	info          gfx.BufferID // HzbInfo
	steps         gfx.BufferID // one HzbStep a level, stepStride apart
	build         []gfx.BindGroupID

	visible   gfx.BufferID // a word a meshlet of this frame's jobs
	visCap    uint64       // visible's words
	lowFrames int          // frames in a row using at most 3/8 of visCap
	lowPeak   uint64       // the most words needed meanwhile
	group     gfx.BindGroupID

	// sig is the layout visible was written for (cullState.sig), and
	// lod each packet instance's level then; valid is false until it was.
	sig   uint64
	lod   []uint8
	valid bool
	on    bool // this frame culls by the pyramid
	data  []byte
	ones  []byte
}

// hzbLevels returns the pyramid's levels for a w by h view: half the
// view, rounded up, then half that, down to 1x1.
func hzbLevels(w, h uint32) [][3]uint32 {
	return appendHzbLevels(nil, w, h)
}

func appendHzbLevels(l [][3]uint32, w, h uint32) [][3]uint32 {
	var first uint32
	for {
		w, h = (w+1)/2, (h+1)/2
		l = append(l, [3]uint32{first, w, h})
		first += w * h
		if w == 1 && h == 1 || len(l) == maxHzbLevels {
			return l
		}
	}
}

func pyramidSize(w, h uint32) (bytes, levels uint64) {
	var buf [maxHzbLevels][3]uint32
	l := appendHzbLevels(buf[:0], w, h)
	last := l[len(l)-1]
	return 4 * (uint64(last[0]) + uint64(last[1])*uint64(last[2])), uint64(len(l))
}

// stepStride is the distance between the HzbSteps of the levels: the
// device's uniform offset alignment.
func (r *Renderer) stepStride() uint64 {
	return max(256, r.limits.MinUniformBufferOffsetAlignment)
}

// occlusionPyramid makes the view's pyramid objects for its targets'
// size bucket, if it has none, and lays out its levels for the view's
// size: the buffer holds the bucket's pyramid, so a view resized inside
// its bucket only rewrites the levels' steps.
func (r *Renderer) occlusionPyramid(t *viewTargets) error {
	o := &t.occ
	if o.hzb == 0 || o.bw != t.bw || o.bh != t.bh {
		if err := r.allocPyramid(t); err != nil {
			o.freePyramid(r)
			return err
		}
	}
	if o.w == t.w && o.h == t.h {
		return nil
	}
	o.w, o.h, o.valid = 0, 0, false
	o.levels = appendHzbLevels(o.levels[:0], t.w, t.h) // no more levels than the bucket's
	stride := r.stepStride()
	steps := make([]byte, uint64(len(o.levels))*stride)
	for k, l := range o.levels {
		s := gpuHzbStep{Src: [4]uint32{0, t.w, t.h, 1}, Dst: [4]uint32{l[0], l[1], l[2], 0}}
		if k > 0 {
			p := o.levels[k-1]
			s.Src = [4]uint32{p[0], p[1], p[2], 0}
		}
		s.Encode(steps[uint64(k)*stride:])
	}
	if err := r.dev.WriteBuffer(o.steps, 0, steps); err != nil {
		return err
	}
	o.w, o.h = t.w, t.h
	return nil
}

// allocPyramid makes the pyramid's buffers and per-level groups for the
// view's targets' size.
func (r *Renderer) allocPyramid(t *viewTargets) error {
	o := &t.occ
	o.freePyramid(r)
	o.bw, o.bh = t.bw, t.bh
	size, n := pyramidSize(t.bw, t.bh)
	var err error
	if o.hzb, err = r.dev.CreateBuffer(&gfx.BufferDesc{Label: "occlusion.hzb", Size: size,
		Usage: gfx.BufferStorage, Tag: gfx.MemRenderTarget}); err != nil {
		return err
	}
	if o.info, err = r.dev.CreateBuffer(&gfx.BufferDesc{Label: "occlusion.info", Size: gpuHzbInfoSize,
		Usage: gfx.BufferUniform | gfx.BufferCopyDst, Tag: gfx.MemRenderTarget}); err != nil {
		return err
	}
	stride := r.stepStride()
	if o.steps, err = r.dev.CreateBuffer(&gfx.BufferDesc{Label: "occlusion.steps", Size: n * stride,
		Usage: gfx.BufferUniform | gfx.BufferCopyDst, Tag: gfx.MemRenderTarget}); err != nil {
		return err
	}
	for k := range n {
		b := hzbComputeBindings{HzbDepth: t.depth, HzbLevels: o.hzb, HzbStep: o.steps}
		e := b.entries()
		e[2].Offset = k * stride
		g, err := r.dev.CreateBindGroup(&gfx.BindGroupDesc{Label: "occlusion.build", Layout: r.lay.hzbCompute, Entries: e})
		if err != nil {
			return err
		}
		o.build = append(o.build, g)
	}
	return nil
}

// occlusionBegin readies the view's occlusion objects for this frame's
// jobs and writes its HzbInfo, before the first phase.
func (r *Renderer) occlusionBegin(t *viewTargets) error {
	o, c := &t.occ, &r.cull
	if err := r.occlusionPyramid(t); err != nil {
		return err
	}
	need := uint64(c.meshletCount)
	trim := false
	if o.visible != 0 && o.visCap > 1024 && need <= o.visCap/8*3 {
		// Trim a record a large room grew, after sustained low use.
		o.lowPeak = max(o.lowPeak, need)
		if o.lowFrames++; o.lowFrames >= instanceTrimFrames {
			trim = true
		}
	} else {
		o.lowFrames, o.lowPeak = 0, 0
	}
	if o.visible == 0 || o.visCap < need || trim {
		if o.visible != 0 {
			r.Defer(o.visible.Resource())
		}
		if trim {
			o.visCap, need = 1024, o.lowPeak
			o.lowFrames, o.lowPeak = 0, 0
		}
		o.visCap = max(o.visCap, 1024)
		for o.visCap < need {
			o.visCap *= 2
		}
		o.visCap = min(o.visCap, r.cullLimit()/4)
		var err error
		if o.visible, err = r.dev.CreateBuffer(&gfx.BufferDesc{Label: "occlusion.visible", Size: o.visCap * 4,
			Usage: gfx.BufferStorage | gfx.BufferCopyDst | gfx.BufferCopySrc, Tag: gfx.MemMesh}); err != nil {
			return err
		}
		o.valid = false
		if o.group != 0 {
			r.Defer(o.group.Resource())
			o.group = 0
		}
	}
	if o.group == 0 {
		b := occlusionComputeBindings{OccHzb: o.hzb, OccInfo: o.info, OccVisible: o.visible}
		g, err := r.dev.CreateBindGroup(&gfx.BindGroupDesc{Label: "occlusion", Layout: r.lay.occlusionCompute, Entries: b.entries()})
		if err != nil {
			return err
		}
		o.group = g
	}
	o.on = !r.cfg.NoOcclusionCulling
	info := gpuHzbInfo{Size: mgl32.Vec4{float32(t.w), float32(t.h), 0, 0}}
	for k, l := range o.levels {
		info.Levels[k] = [4]uint32{l[0], l[1], l[2], 0}
	}
	info.Params[0] = uint32(len(o.levels))
	if o.valid && o.sig == c.sig && len(o.lod) == len(r.instLOD) {
		info.Params[1] = 1
		// An instance whose level changed has another level's meshlets in
		// its words: all visible, so the first phase draws it all.
		for k, pi := range c.jobInst {
			if o.lod[pi] == r.instLOD[pi] {
				continue
			}
			n := 4 * int(c.jobWords[k])
			for len(o.ones) < n {
				o.ones = append(o.ones, 1, 0, 0, 0)
			}
			if err := r.dev.WriteBuffer(o.visible, 4*uint64(c.instBase[pi]), o.ones[:n]); err != nil {
				return err
			}
		}
	}
	o.lod = append(o.lod[:0], r.instLOD...)
	if o.on {
		info.Params[2] = 1
	}
	o.data = append(o.data[:0], make([]byte, gpuHzbInfoSize)...)
	info.Encode(o.data)
	return r.dev.WriteBuffer(o.info, 0, o.data)
}

// encodeOcclusion builds the view's pyramid from the first phase's depth
// and runs the second phase; the prepass then draws what it appended.
func (r *Renderer) encodeOcclusion(ctx *gfx.PassContext, t *viewTargets) {
	o, c, cmds := &t.occ, &r.cull, ctx.Cmds
	r.encodePyramid(cmds, ctx.FrameGroup, o)
	r.cullDispatch(ctx, t, c.lateSetup, (c.nJobs+63)/64, 1, 1)
	y, z := c.jobGrid()
	r.cullDispatch(ctx, t, c.cullLate, (c.maxMeshlets+63)/64, y, z)
	o.sig, o.valid = c.sig, true
}

func (o *occlusionTargets) freePyramid(r *Renderer) {
	for _, b := range []*gfx.BufferID{&o.hzb, &o.info, &o.steps} {
		if *b != 0 {
			r.Defer(b.Resource())
			*b = 0
		}
	}
	for _, g := range o.build {
		r.Defer(g.Resource())
	}
	o.build, o.levels = o.build[:0], nil
	o.bw, o.bh, o.w, o.h = 0, 0, 0, 0
	if o.group != 0 {
		r.Defer(o.group.Resource())
		o.group = 0
	}
	o.valid = false
}

func (o *occlusionTargets) free(r *Renderer) {
	o.freePyramid(r)
	if o.visible != 0 {
		r.Defer(o.visible.Resource())
		o.visible, o.visCap = 0, 0
	}
}

// MeshletVisibility counts the meshlets of the last frame's culled
// instances in view i, which v describes as it was drawn. Visible is what
// the late phase found in view; Outside left the frustum or faced away,
// by the CPU's copy of the shader's test (Backfacing of those faced
// away inside the frustum); Occluded is the rest, hidden by the pyramid.
type MeshletVisibility struct {
	Meshlets, Visible, Outside, Backfacing, Occluded int
}

// MeshletVisibility reads back the late phase's record of view i's last
// frame. It waits for the GPU and needs a device that reads buffers.
func (r *Renderer) MeshletVisibility(i int, v gfx.View) (MeshletVisibility, error) {
	var out MeshletVisibility
	rd, ok := r.dev.(gfx.BufferReader)
	if !ok {
		return out, fmt.Errorf("%w: the device cannot read buffers", gfx.ErrUnsupported)
	}
	if i < 0 || i >= len(r.views) {
		return out, fmt.Errorf("render: view %d has not been rendered", i)
	}
	o, c := &r.views[i].occ, &r.cull
	if !o.valid || !o.on || len(c.jobInst) == 0 {
		return out, fmt.Errorf("render: view %d has no occlusion record", i)
	}
	words := make([]byte, 4*int(c.meshletCount))
	if err := rd.ReadBuffer(o.visible, 0, words); err != nil {
		return out, err
	}
	vp := v.Proj.Mul4(v.View)
	eye := v.View.Inv().Col(3).Vec3()
	var planes [5]mgl32.Vec4
	for k, p := range [5][2]int{{3, 0}, {3, 0}, {3, 1}, {3, 1}, {3, 2}} {
		a, b := vp.Row(p[0]), vp.Row(p[1])
		if k%2 == 0 && k < 4 {
			planes[k] = a.Add(b)
		} else {
			planes[k] = a.Sub(b)
		}
	}
	for k, pi := range c.jobInst {
		base := int(c.instBase[pi])
		xf := c.jobXform[k]
		s := maxScale(xf)
		for m, ml := range c.jobLevel[k].meshlets {
			out.Meshlets++
			if binary.LittleEndian.Uint32(words[4*(base+m):]) != 0 {
				out.Visible++
				continue
			}
			centre := xf.Mul4x1(ml.Center.Vec4(1)).Vec3()
			radius := ml.Radius * s
			outside := false
			for _, p := range planes {
				if p.Vec3().Dot(centre)+p[3] < -radius*p.Vec3().Len() {
					outside = true
					break
				}
			}
			if !outside && ml.ConeCutoff < 1 {
				apex := xf.Mul4x1(ml.ConeApex.Vec4(1)).Vec3()
				axis := xf.Mul4x1(ml.ConeAxis.Vec4(0)).Vec3().Normalize()
				if apex.Sub(eye).Normalize().Dot(axis) >= ml.ConeCutoff {
					outside = true
					out.Backfacing++
				}
			}
			if outside || math.IsNaN(float64(centre[0])) {
				out.Outside++
			} else {
				out.Occluded++
			}
		}
	}
	return out, nil
}

func (r *Renderer) encodePyramid(cmds *gfx.CommandList, frame gfx.BindGroupID, o *occlusionTargets) {
	for k, l := range o.levels {
		cmds.BeginCompute()
		cmds.SetPipeline(r.cull.hzb)
		cmds.SetBindGroup(0, frame)
		cmds.SetBindGroup(1, o.build[k])
		cmds.Dispatch((l[1]+7)/8, (l[2]+7)/8, 1)
		cmds.EndPass()
	}
}
