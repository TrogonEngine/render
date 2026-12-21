package render

import (
	"math/bits"
	"slices"

	"github.com/go-gl/mathgl/mgl32"
	"github.com/trogonengine/core/contracts/gfx"
)

// Indirect commands can select instance ranges but cannot switch materials.
// Limit the encoded command list, especially in automatic mode. The last
// workgroup handles at most 256 records per lane.
const (
	mixedMaxRecords  = 16384
	mixedMaxGroups   = 16
	mixedMaxCommands = 2048
)

type mixedTransparency struct {
	layout            gfx.BindGroupLayoutID
	sort, merge, emit gfx.PipelineID
	failed            bool
	staging           []byte
}

type mixedBuffers struct {
	group                      gfx.BindGroupID
	blocks, keys, output, args gfx.BufferID
	capacity, idle             int
	blocksMirror, keysMirror   []byte
	// The sorted instance stream belongs to this view. Retain only group
	// indices so shader reloads can resolve fresh pipelines on replay.
	indices         []int
	frustum         instanceCamera
	view            mgl32.Mat4
	count, commands int
}

func (b *mixedBuffers) free(r *Renderer) {
	r.Defer(b.group.Resource())
	for _, id := range []gfx.BufferID{b.blocks, b.keys, b.output, b.args} {
		r.Defer(id.Resource())
	}
	*b = mixedBuffers{}
}

func (s *mixedTransparency) releaseBuffers(r *Renderer) {
	for i := range r.views {
		r.views[i].mixed.free(r)
	}
}

func (s *mixedTransparency) free(r *Renderer) {
	s.releaseBuffers(r)
	r.Defer(s.sort.Resource())
	r.Defer(s.merge.Resource())
	r.Defer(s.emit.Resource())
	r.Defer(s.layout.Resource())
	*s = mixedTransparency{}
}

func (s *mixedTransparency) ensure(r *Renderer, b *mixedBuffers, capacity int) error {
	var err error
	if s.layout == 0 {
		desc := layoutCameraSortCompute()
		if s.layout, err = r.dev.CreateBindGroupLayout(&desc); err != nil {
			return err
		}
		if err = r.computePipelines("camera_sort_compute.wgsl", "trogon.camera.mixed", []gfx.BindGroupLayoutID{s.layout}, map[string]*gfx.PipelineID{
			"cs_mixed": &s.sort, "cs_merge": &s.merge, "cs_mixed_draw": &s.emit,
		}); err != nil {
			return err
		}
	}
	if b.capacity >= capacity {
		return nil
	}
	b.free(r)
	for _, spec := range []struct {
		id   *gfx.BufferID
		desc gfx.BufferDesc
	}{
		{&b.blocks, gfx.BufferDesc{Label: "camera.mixed.blocks", Size: (mixedMaxGroups + 1) * gpuCasterBlockSize, Usage: gfx.BufferStorage | gfx.BufferCopyDst, Tag: gfx.MemInstance}},
		{&b.keys, gfx.BufferDesc{Label: "camera.mixed.keys", Size: uint64(capacity) * 16, Usage: gfx.BufferStorage | gfx.BufferCopyDst, Tag: gfx.MemInstance}},
		{&b.output, gfx.BufferDesc{Label: "camera.mixed.output", Size: uint64(capacity) * instanceStride, Usage: gfx.BufferStorage | gfx.BufferVertex, Tag: gfx.MemInstance}},
		{&b.args, gfx.BufferDesc{Label: "camera.mixed.args", Size: mixedMaxCommands * casterDrawBytes, Usage: gfx.BufferStorage | gfx.BufferIndirect | gfx.BufferCopySrc, Tag: gfx.MemInstance}},
	} {
		if *spec.id, err = r.dev.CreateBuffer(&spec.desc); err != nil {
			return err
		}
	}
	entries := cameraSortComputeBindings{SortFrame: r.cur.uniform, SortBlocks: b.blocks, SortBounds: b.keys, SortSource: r.instBuf, SortOutput: b.output, SortArgs: b.args}
	b.group, err = r.dev.CreateBindGroup(&gfx.BindGroupDesc{Label: "camera.mixed", Layout: s.layout, Entries: entries.entries()})
	if err != nil {
		return err
	}
	b.capacity = capacity
	return nil
}

type mixedGroup struct {
	index int
	count int
	pipe  gfx.PipelineID
	mat   *material
	mesh  *mesh
}

func (g *mixedGroup) resolve(r *Renderer) bool {
	var ok bool
	if g.index < 0 {
		g.pipe, ok, _ = r.ready(r.quadRuns[-1-g.index].key)
		return ok
	}
	b := r.blended[g.index]
	g.mat, g.mesh, ok = r.batchObjects(b)
	if !ok {
		return false
	}
	g.pipe, ok, _ = r.readyFor(r.sceneKey(r.materialShape(g.mesh, g.mat.lit, b), false), b.mirrored)
	return ok
}

// Retain complete sorted mesh streams across frames that only update
// lighting or temporal history. Scene patches can change packed colors or
// probe indices even when the ordering keys stay identical.
func (s *mixedTransparency) prepare(r *Renderer, reuse bool) {
	if s.layout == 0 {
		return
	}
	a := r.scenes.source
	changed := !reuse || a != nil && (a.probeBoxes || len(a.dirty) != 0 || len(a.weights) != 0 || a.tail != 0)
	for i := range r.views {
		b := &r.views[i].mixed
		if b.group == 0 {
			continue
		}
		if changed {
			b.indices = b.indices[:0]
		}
		b.idle++
		if b.idle >= instanceTrimFrames {
			b.free(r)
		}
	}
}

func (b *mixedBuffers) replay(r *Renderer, ctx *gfx.PassContext) bool {
	if len(b.indices) == 0 || b.view != ctx.View.View || b.frustum != r.cur.frustum {
		return false
	}
	var groups [mixedMaxGroups]mixedGroup
	for i, index := range b.indices {
		groups[i].index = index
		if !groups[i].resolve(r) {
			return false
		}
	}
	b.draw(r, ctx, groups[:len(b.indices)])
	if r.resident.stream.active == 0 || r.resident.direct {
		r.resident.stats.ReusedViews++
	}
	return true
}

func (s *mixedTransparency) encode(r *Renderer, ctx *gfx.PassContext, draws []transparentDraw) (bool, error) {
	n := len(draws)
	if n < gpuCasterMinBatch || n > mixedMaxRecords || !r.resident.stream.enabled || r.resident.sortActive || s.failed ||
		r.dev.Caps().Backend != gfx.BackendVulkan || !r.dev.Caps().Features.Has(gfx.FeatureIndirectFirstInstance) ||
		r.limits.MaxComputeWorkgroupStorageSize < 16384 || uint64((n+casterLanes-1)/casterLanes) > r.limits.MaxComputeWorkgroupsPerDimension ||
		r.instCap > 1<<25 || uint64(len(ctx.Packet.Instances))+uint64(len(r.quadLayers)) > 1<<32 {
		return false, nil
	}
	capacity := 1 << bits.Len(uint(n-1))
	if uint64(capacity)*instanceStride > r.cullLimit() || mixedMaxCommands*casterDrawBytes > r.cullLimit() {
		return false, nil
	}
	var storage [mixedMaxGroups]mixedGroup
	groups := storage[:0]
	largest := 0
	s.staging = slices.Grow(s.staging[:0], n*16)[:n*16]
	group := -1
	for i, d := range draws {
		if i == 0 || draws[i-1].group != d.group {
			group = len(groups)
			// Billboards with the same pipeline can share a command,
			// including nonconsecutive runs in the packed input.
			if d.group < 0 {
				for j, g := range groups {
					if g.index < 0 && r.quadRuns[-1-g.index].key == r.quadRuns[-1-d.group].key {
						group = j
						break
					}
				}
			}
			if group == len(groups) {
				if len(groups) == cap(groups) {
					return false, nil
				}
				groups = append(groups, mixedGroup{index: d.group})
			}
		}
		groups[group].count++
		largest = max(largest, groups[group].count)
		first := d.first
		if d.group < 0 {
			first += uint32(len(r.order))
		}
		out := s.staging[i*16:]
		putU32(out, uint32(d.layer))
		putF32(out[4:], d.depth)
		putU32(out[8:], uint32(d.packet))
		putU32(out[12:], uint32(group)<<25|first)
	}
	// Each descending subsequence can include at most one occurrence of
	// the largest group. Thus the number of descents is bounded by the
	// number of other records. Each descent begins another material cycle.
	commands := len(groups) * (n - largest + 1)
	if len(groups) < 2 || commands > mixedMaxCommands || !r.cfg.GPUInstances && commands > 128 {
		return false, nil
	}
	tiles := uint32((n + sortTileSize - 1) / sortTileSize)
	var blocks [(mixedMaxGroups + 1) * gpuCasterBlockSize]byte
	header := gpuCasterBlock{Span: [4]uint32{uint32(commands), uint32(len(groups))}, Draw: [4]uint32{0, uint32(bits.Len32(tiles-1)%2) * 4, uint32(n)}}
	header.Encode(blocks[:])
	for i := range groups {
		g := &groups[i]
		if !g.resolve(r) {
			return false, nil
		}
		var job gpuCasterBlock
		if g.index < 0 {
			job.Draw = [4]uint32{6, 0, 3}
		} else {
			idx := batchRange(r.blended[g.index], g.mesh)
			job.Draw = [4]uint32{idx.Count, idx.First, 4}
		}
		job.Encode(blocks[(1+i)*gpuCasterBlockSize:])
	}
	buf := &r.cur.mixed
	if err := s.ensure(r, buf, capacity); err != nil {
		s.free(r)
		s.failed = true
		r.log.Warn("render: using CPU mixed transparency order", "err", err)
		return false, nil
	}
	if err := writeResidentRecords(r.dev, buf.blocks, &buf.blocksMirror, blocks[:(len(groups)+1)*gpuCasterBlockSize], gpuCasterBlockSize); err != nil {
		return false, err
	}
	if err := writeResidentRecords(r.dev, buf.keys, &buf.keysMirror, s.staging, 16); err != nil {
		return false, err
	}
	c := ctx.Cmds
	dispatch := func(pipe gfx.PipelineID, x, y uint32) {
		c.BeginCompute()
		c.SetPipeline(pipe)
		c.SetBindGroup(0, buf.group)
		c.Dispatch(x, y, 1)
		c.EndPass()
		r.resident.stats.Dispatches++
	}
	dispatch(s.sort, tiles, 1)
	for width := uint32(1); width < tiles; width *= 2 {
		row := width * casterLanes
		dispatch(s.merge, (uint32(n)+row-1)/row, width)
	}
	dispatch(s.emit, 1, 1)
	buf.count, buf.commands = n, commands
	buf.indices = buf.indices[:0]
	if r.resident.revision != 0 && len(ctx.Packet.Billboards) == 0 {
		buf.frustum, buf.view = r.cur.frustum, ctx.View.View
		for _, g := range groups {
			buf.indices = append(buf.indices, g.index)
		}
	}
	buf.draw(r, ctx, groups)
	return true, nil
}

func (buf *mixedBuffers) draw(r *Renderer, ctx *gfx.PassContext, groups []mixedGroup) {
	c := ctx.Cmds
	buf.idle = 0
	r.resident.stats.Batches += uint32(len(groups))
	r.resident.stats.Candidates += uint32(buf.count)
	c.BeginPass(r.viewPass(ctx))
	c.SetBindGroup(0, ctx.FrameGroup)
	c.SetBindGroup(1, r.cur.litGroup)
	var bound gfx.PipelineID
	for i := range buf.commands {
		g := &groups[i%len(groups)]
		if bound != g.pipe {
			c.SetPipeline(g.pipe)
			bound = g.pipe
		}
		offset := uint64(i) * casterDrawBytes
		if g.index < 0 {
			c.SetVertexBuffer(0, buf.output, 0)
			c.DrawIndirect(buf.args, offset)
		} else {
			c.SetBindGroup(2, g.mat.group)
			r.bindShape(r.blended[g.index], g.mesh)
			c.SetVertexBuffer(0, g.mesh.vbuf, 0)
			c.SetVertexBuffer(1, buf.output, 0)
			c.SetIndexBuffer(g.mesh.ibuf, gfx.IndexUint32, 0)
			c.DrawIndexedIndirect(buf.args, offset)
		}
	}
	c.EndPass()
	ctx.ColorLoad, ctx.DepthLoad = gfx.LoadKeep, gfx.LoadKeep
}
