package render

import (
	"encoding/binary"
	"math"
	"math/bits"
	"slices"
	"sort"

	"github.com/go-gl/mathgl/mgl32"
	"github.com/trogonengine/core/contracts/gfx"
)

// A single indirect draw cannot change its texture between billboards.
type mixedQuadKey struct {
	pipe gfx.PipelineKey
	look gfx.BindGroupID
}

func (q *quadRun) mixedKey() mixedQuadKey {
	return mixedQuadKey{q.key, q.look}
}

type mixedTransparency struct {
	layout            gfx.BindGroupLayoutID
	sort, merge, emit gfx.PipelineID
	failed            bool
	staging, blocks   []byte
	groups            []mixedGroup
	quads             map[mixedQuadKey]int
	plan              mixedPlan
}

type mixedBuffers struct {
	consumedQuads                        bool // packed billboards are part of this view's mixed draw
	group                                gfx.BindGroupID
	blocks, keys, output, args           gfx.BufferID
	capacity, blockCap, commandCap, idle int
	blocksMirror, keysMirror             []byte
	// The sorted instance stream belongs to this view. Retain only group
	// indices so shader reloads can resolve fresh pipelines on replay.
	indices        []int
	frustum        instanceCamera
	view           mgl32.Mat4
	count          int
	world, pending bool
	zeroBase       bool
	parts          []gpuCasterBlock
	commands       []uint32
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

// Bounds are read as vec4s. Even at an odd, device-limited capacity the
// final pair of material IDs needs a full vector at the end of the buffer.
func mixedKeyBytes(n int) int { return 16 * (n + (n+1)/2) }

func (s *mixedTransparency) ensure(r *Renderer, b *mixedBuffers, n, blocks, commands int) error {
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
	if b.capacity >= n && b.blockCap >= blocks && b.commandCap >= commands {
		return nil
	}
	// Grow the three streams independently. Clamp rounding to the actual
	// binding limit, which need not be a power of two.
	grow := func(n, stride int) int {
		return int(min(uint64(1)<<bits.Len(uint(n-1)), r.cullLimit()/uint64(stride)))
	}
	capacity := grow(max(n, b.capacity), instanceStride)
	blockCap := grow(max(blocks, b.blockCap), gpuCasterBlockSize)
	commandCap := grow(max(commands, b.commandCap), casterDrawBytes)
	b.free(r)
	for _, spec := range []struct {
		id   *gfx.BufferID
		desc gfx.BufferDesc
	}{
		{&b.blocks, gfx.BufferDesc{Label: "camera.mixed.blocks", Size: uint64(blockCap) * gpuCasterBlockSize, Usage: gfx.BufferStorage | gfx.BufferCopyDst, Tag: gfx.MemInstance}},
		{&b.keys, gfx.BufferDesc{Label: "camera.mixed.keys", Size: uint64(mixedKeyBytes(capacity)), Usage: gfx.BufferStorage | gfx.BufferCopyDst, Tag: gfx.MemInstance}},
		{&b.output, gfx.BufferDesc{Label: "camera.mixed.output", Size: uint64(capacity) * instanceStride, Usage: gfx.BufferStorage | gfx.BufferVertex, Tag: gfx.MemInstance}},
		{&b.args, gfx.BufferDesc{Label: "camera.mixed.args", Size: uint64(commandCap) * casterDrawBytes, Usage: gfx.BufferStorage | gfx.BufferIndirect | gfx.BufferCopySrc, Tag: gfx.MemInstance}},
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
	b.capacity, b.blockCap, b.commandCap = capacity, blockCap, commandCap
	return nil
}

type mixedGroup struct {
	index int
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
	g.pipe, ok, _ = r.readyFor(r.dispersed(r.sceneKey(r.materialShape(g.mesh, g.mat.lit, b), false), g.mat, b.mirrored), b.mirrored)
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
		// An eye skipped after a change missed a generation. Repack it
		// before replay, even when the next publication is unchanged.
		canPatch := reuse && b.world && a != nil && a.tail == 0 && r.scenes.patchable && len(a.dirty) <= b.count/4
		if b.pending || changed && !canPatch {
			b.indices = b.indices[:0]
		}
		b.pending = changed && len(b.indices) > 0
		b.idle++
		if b.idle >= instanceTrimFrames {
			b.free(r)
		}
	}
}

// patch updates only the spheres whose mesh slots are in this eye's
// immutable candidate list. No extra per-scene reverse map is required.
func (b *mixedBuffers) patch(r *Renderer) error {
	meta := b.keysMirror[b.count*16:]
	at := func(i int) uint32 { return binary.LittleEndian.Uint32(meta[8*i+4:]) }
	var u instanceUploads
	for _, packet := range r.scenes.source.dirty {
		slot := r.scenes.slots[packet]
		i := sort.Search(b.count, func(i int) bool { return at(i) >= slot })
		if i == b.count || at(i) != slot {
			continue
		}
		v := r.spheres[packet]
		if updateRecord16(b.keysMirror[i*16:], v[0], v[1], v[2], math.Float32bits(v[3])) {
			u.add(i*16, (i+1)*16)
		}
	}
	if err := u.write(r.dev, b.keys, b.keysMirror); err != nil {
		b.keysMirror = b.keysMirror[:0]
		b.indices = b.indices[:0]
		return err
	}
	return nil
}

func (b *mixedBuffers) replay(r *Renderer, ctx *gfx.PassContext) (bool, error) {
	changed := b.view != ctx.View.View || b.frustum != r.cur.frustum
	if len(b.indices) == 0 || changed && !b.world {
		return false, nil
	}
	s := &r.resident.mixed
	s.groups = slices.Grow(s.groups[:0], len(b.indices))[:len(b.indices)]
	groups := s.groups
	defer clear(groups) // release mesh and material pointers after this view
	for i, index := range b.indices {
		groups[i] = mixedGroup{index: index}
		if !groups[i].resolve(r) {
			return false, nil
		}
	}
	if b.pending {
		// Stable batch membership means old slots are still sorted. The
		// packet's edit list is already ordered by packed slot.
		if err := b.patch(r); err != nil {
			return false, err
		}
		b.pending = false
		changed = true
	}
	if changed {
		// The stable schedule and world-space spheres do not depend on
		// the camera. A moving view needs no CPU visibility scan.
		s.dispatch(r, ctx, b)
		b.draw(r, ctx, groups)
		return true, nil
	}
	b.draw(r, ctx, groups)
	if r.resident.stream.active == 0 || r.resident.direct {
		r.resident.stats.ReusedViews++
	}
	return true, nil
}

func (s *mixedTransparency) eligible(r *Renderer, ctx *gfx.PassContext, n int) bool {
	limit := min(r.limits.MaxComputeWorkgroupsPerDimension, 1<<32-1)
	if n < gpuCasterMinBatch || !r.resident.stream.enabled || r.resident.sortActive || s.failed ||
		!r.cameraSortSupported() ||
		uint64(len(ctx.Packet.Instances))+uint64(len(r.quadLayers)) > 1<<32 ||
		uint64(n) > uint64(r.instCap) || n > int(^uint(0)>>1)/64 {
		return false
	}
	tiles := uint32((n + sortTileSize - 1) / sortTileSize)
	if uint64(tiles) > limit || uint64((n+casterLanes-1)/casterLanes) > limit*limit {
		return false
	}

	return true
}

// encodeWorld tries a camera-independent material schedule before the
// CPU visits any mesh instance. Billboard runs have already been filtered
// and packed for the eye. They participate in the same GPU sort.
func (s *mixedTransparency) encodeWorld(r *Renderer, ctx *gfx.PassContext) (bool, error) {
	if len(r.blended) == 0 || !r.resident.stream.enabled || r.resident.sortActive || s.failed {
		return false, nil
	}
	n, largest := 0, 0
	for _, b := range r.blended {
		if r.resident.indirect(b) {
			return false, nil
		}
		n += int(b.count)
		largest = max(largest, int(b.count))
	}
	for _, q := range r.quadRuns {
		if q.view == ctx.ViewIndex {
			n += int(q.size)
			largest = max(largest, int(q.size))
		}
	}
	if !s.eligible(r, ctx, n) {
		return false, nil
	}
	s.groups = s.groups[:0]
	for i := range r.blended {
		s.groups = append(s.groups, mixedGroup{index: i})
	}
	clear(s.quads)
	for run, q := range r.quadRuns {
		if q.view != ctx.ViewIndex {
			continue
		}
		if _, found := s.quads[q.mixedKey()]; found {
			continue
		}
		if s.quads == nil {
			s.quads = make(map[mixedQuadKey]int)
		}
		s.quads[q.mixedKey()] = len(s.groups)
		s.groups = append(s.groups, mixedGroup{index: -1 - run})
	}
	s.plan.zeroBase = !r.dev.Caps().Features.Has(gfx.FeatureIndirectFirstInstance)
	if !s.plan.fixed(n, len(s.groups), largest) {
		return false, nil
	}
	size := mixedKeyBytes(n)
	s.staging = slices.Grow(s.staging[:0], size)[:size]
	if n%2 != 0 {
		clear(s.staging[size-8:])
	}
	// Reuse the existing 24-byte input. Mesh records carry world bounds
	// instead of visible depth keys. The second table carries group and
	// source index, since the global group ID is already the schedule rank.
	meta := s.staging[n*16:]
	i := 0
	for group, b := range r.blended {
		for j := range b.count {
			slot := b.first + j
			sphere := r.spheres[r.order[slot]]
			putFloats(s.staging[i*16:], sphere[:])
			putU32(meta[i*8:], uint32(group))
			putU32(meta[i*8+4:], slot)
			i++
		}
	}
	for _, q := range r.quadRuns {
		if q.view != ctx.ViewIndex {
			continue
		}
		group := uint32(s.quads[q.mixedKey()])
		for j := range q.size {
			at := q.first + j
			pos := r.quadLayers[at]
			out := s.staging[i*16:]
			putU32(out, uint32(pos.layer))
			putF32(out[4:], pos.z)
			putU32(out[8:], uint32(len(ctx.Packet.Instances))+at)
			putU32(out[12:], 0)
			putU32(meta[i*8:], group)
			putU32(meta[i*8+4:], uint32(len(r.order))+at)
			i++
		}
	}
	return s.encodePlan(r, ctx, n, true)
}

func (s *mixedTransparency) encode(r *Renderer, ctx *gfx.PassContext, draws []transparentDraw) (bool, error) {
	n := len(draws)
	if !s.eligible(r, ctx, n) {
		return false, nil
	}
	s.groups = s.groups[:0]
	clear(s.quads)
	group := -1
	s.plan.zeroBase = !r.dev.Caps().Features.Has(gfx.FeatureIndirectFirstInstance)
	s.plan.reset(n)
	// The first n vectors hold depth keys and slots. A second table
	// holds pairs of global material ID and rank within the local schedule.
	keyBytes := mixedKeyBytes(n)
	s.staging = slices.Grow(s.staging[:0], keyBytes)[:keyBytes]
	for i, d := range draws {
		if i == 0 || draws[i-1].group != d.group {
			group = len(s.groups)
			if d.group < 0 {
				key := r.quadRuns[-1-d.group].mixedKey()
				if id, ok := s.quads[key]; ok {
					group = id
				} else {
					if s.quads == nil {
						s.quads = make(map[mixedQuadKey]int)
					}
					s.quads[key] = group
				}
			}
			if group == len(s.groups) {
				s.groups = append(s.groups, mixedGroup{index: d.group})
			}
		}
		first := d.first
		if d.group < 0 {
			first += uint32(len(r.order))
		}
		s.plan.items[i] = mixedItem{original: uint32(i), group: uint32(group)}
		out := s.staging[i*16:]
		putU32(out, uint32(d.layer))
		putF32(out[4:], d.depth)
		putU32(out[8:], uint32(d.packet))
		putU32(out[12:], first)
	}
	if len(s.groups) < 2 {
		return false, nil
	}
	if n%2 != 0 {
		// Padding of the last material pair can contain keys from a larger view.
		clear(s.staging[keyBytes-8:])
	}
	s.plan.build(draws, len(s.groups), s.staging[n*16:])
	return s.encodePlan(r, ctx, n, false)
}

func (s *mixedTransparency) encodePlan(r *Renderer, ctx *gfx.PassContext, n int, world bool) (bool, error) {
	groups := s.groups
	defer clear(groups)
	tiles := uint32((n + sortTileSize - 1) / sortTileSize)
	limit := min(r.limits.MaxComputeWorkgroupsPerDimension, 1<<32-1)
	parts := len(s.plan.parts)
	commands := len(s.plan.commands)
	blockCount := 1 + len(groups) + parts
	if uint64(blockCount)*gpuCasterBlockSize > r.cullLimit() || uint64(commands)*casterDrawBytes > r.cullLimit() || uint64(parts) > limit*limit {
		return false, nil
	}
	s.blocks = slices.Grow(s.blocks[:0], blockCount*gpuCasterBlockSize)[:blockCount*gpuCasterBlockSize]
	// The shared merge shader indexes the job by Draw.w and uses Span.z
	// as the first output slot. Both are zero for the per-view mixed stream.
	header := gpuCasterBlock{
		Span: [4]uint32{uint32(commands), uint32(len(groups)), 0, uint32(parts)},
		Draw: [4]uint32{0, uint32(bits.Len32(tiles-1)%2) * 4, uint32(n)},
	}
	if world {
		header.Draw[0] = 1
	}
	if s.plan.zeroBase {
		header.Draw[0] |= 2
	}
	header.Encode(s.blocks)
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
		job.Encode(s.blocks[(1+i)*gpuCasterBlockSize:])
	}
	for i := range s.plan.parts {
		s.plan.parts[i].Encode(s.blocks[(1+len(groups)+i)*gpuCasterBlockSize:])
	}
	buf := &r.cur.mixed
	if err := s.ensure(r, buf, n, blockCount, commands); err != nil {
		s.free(r)
		s.failed = true
		r.log.Warn("render: using CPU mixed transparency order", "err", err)
		return false, nil
	}
	buf.indices = buf.indices[:0]
	if err := writeResidentRecords(r.dev, buf.blocks, &buf.blocksMirror, s.blocks, gpuCasterBlockSize); err != nil {
		return false, err
	}
	if err := writeResidentRecords(r.dev, buf.keys, &buf.keysMirror, s.staging, 16); err != nil {
		return false, err
	}
	buf.pending = false
	buf.world, buf.zeroBase = world, s.plan.zeroBase
	buf.parts, s.plan.parts = s.plan.parts, buf.parts
	buf.count = n
	buf.commands, s.plan.commands = s.plan.commands, buf.commands
	if r.resident.revision != 0 && len(ctx.Packet.Billboards) == 0 {
		for _, g := range groups {
			buf.indices = append(buf.indices, g.index)
		}
	}
	s.dispatch(r, ctx, buf)
	buf.draw(r, ctx, groups)
	return true, nil
}

func (s *mixedTransparency) dispatch(r *Renderer, ctx *gfx.PassContext, buf *mixedBuffers) {
	buf.frustum, buf.view = r.cur.frustum, ctx.View.View
	n, parts := buf.count, len(buf.parts)
	tiles := uint32((n + sortTileSize - 1) / sortTileSize)
	limit := min(r.limits.MaxComputeWorkgroupsPerDimension, 1<<32-1)
	c := ctx.Cmds
	dispatch := func(pipe gfx.PipelineID, x, y, z uint32) {
		c.BeginCompute()
		c.SetPipeline(pipe)
		c.SetBindGroup(0, buf.group)
		c.Dispatch(x, y, z)
		c.EndPass()
		r.resident.stats.Dispatches++
	}
	dispatch(s.sort, tiles, 1, 1)
	for width := uint32(1); width < tiles; width *= 2 {
		row := width * casterLanes
		cols := (uint32(n) + row - 1) / row
		x := min(cols, uint32(limit))
		dispatch(s.merge, x, width, (cols+x-1)/x)
	}
	x := min(uint32(parts), uint32(limit))
	dispatch(s.emit, x, (uint32(parts)+x-1)/x, 1)
}

func (buf *mixedBuffers) draw(r *Renderer, ctx *gfx.PassContext, groups []mixedGroup) {
	c := ctx.Cmds
	buf.idle = 0
	buf.consumedQuads = len(ctx.Packet.Billboards) != 0
	r.resident.stats.Batches += uint32(len(groups))
	r.resident.stats.Candidates += uint32(buf.count)
	c.BeginPass(r.viewPass(ctx))
	c.SetBindGroup(0, ctx.FrameGroup)
	c.SetBindGroup(1, r.cur.transparentGroup)
	var bound gfx.PipelineID
	part := 0
	for i, id := range buf.commands {
		g := &groups[id]
		if bound != g.pipe {
			c.SetPipeline(g.pipe)
			bound = g.pipe
		}
		offset := uint64(i) * casterDrawBytes
		var vertexOffset uint64
		if buf.zeroBase {
			// All commands in one cycle share a sorted slot. Exactly one
			// material can draw that slot, with firstInstance always zero.
			p := &buf.parts[part]
			if uint32(i) == p.Span[2]+p.Span[3] {
				part++
				p = &buf.parts[part]
			}
			slot := p.Span[0] + (uint32(i)-p.Span[2])/p.Draw[0]
			vertexOffset = uint64(slot) * instanceStride
		}
		if g.index < 0 {
			c.SetBindGroup(1, r.blendedGroup(r.cur, r.cur.transparentGroup))
			c.SetBindGroup(2, r.quadRuns[-1-g.index].look)
			// A preceding mesh can use group 3 for skin or morph data.
			c.SetBindGroup(3, r.looks.sceneGroup(r.cur))
			c.SetVertexBuffer(0, buf.output, vertexOffset)
			c.DrawIndirect(buf.args, offset)
		} else {
			c.SetBindGroup(1, r.groupFor(r.cur, g.mat, r.cur.transparentGroup))
			c.SetBindGroup(2, g.mat.colorGroup(false))
			r.bindShape(r.blended[g.index], g.mesh)
			c.SetVertexBuffer(0, g.mesh.vbuf, 0)
			c.SetVertexBuffer(1, buf.output, vertexOffset)
			c.SetIndexBuffer(g.mesh.ibuf, gfx.IndexUint32, 0)
			c.DrawIndexedIndirect(buf.args, offset)
		}
	}
	c.EndPass()
	ctx.ColorLoad, ctx.DepthLoad = gfx.LoadKeep, gfx.LoadKeep
}
