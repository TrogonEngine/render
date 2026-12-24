package render

import (
	"cmp"
	"slices"

	"github.com/go-gl/mathgl/mgl32"
	"github.com/trogonengine/core/contracts/gfx"
)

// Keep the instanced vertex upload shared between eyes. Only the draw order
// changes. Equal depths use packet order independently of material batching.
type transparentDraw struct {
	layer  int32
	depth  float32
	packet int
	group  int
	first  uint32
}

type transparentPass struct{ r *Renderer }

func (transparentPass) Name() string     { return "transparent" }
func (transparentPass) OwnTargets() bool { return true }

func (p transparentPass) Encode(ctx *gfx.PassContext) error {
	r := p.r
	r.transparent = r.transparent[:0]
	r.cur.mixed.consumedQuads = false
	if err := r.beginTemporalLayers(ctx); err != nil {
		return err
	}
	if err := r.prepareTransmission(ctx); err != nil {
		return err
	}
	traced := r.cur.path.mode == gfx.TracedFull && r.hidePathGlass()
	if traced {
		defer r.showPathGlass()
	}
	if r.frame.OpticalBlend != 0 {
		return r.drawOptical(ctx)
	}
	// In the ordered pass a slab can also refract a thinner surface
	// or a billboard drawn behind it. Keep those draws in CPU order.
	// Cables read the snapshot but never need a refresh between draws.
	multiple := len(r.blended) > 1 || len(ctx.Packet.Billboards) > 0 || len(r.blended) == 1 && r.blended[0].count > 1
	layered := multiple && r.cur.transparentGroup != r.cur.litGroup && r.hasRefractivePanes(1)
	volumes := len(r.cur.plumes.draws) > 0
	if !layered && !traced && !volumes && !r.cur.taa.layers.split {
		if ok, err := r.cur.mixed.replay(r, ctx); ok || err != nil {
			return err
		}
		if ok, err := r.resident.mixed.encodeWorld(r, ctx); err != nil || ok {
			return err
		}
	}
	draws := r.transparent
	for group, b := range r.blended {
		if r.resident.indirect(b) {
			// A single sorted indirect draw consumes the ordered GPU stream.
			draws = append(draws, transparentDraw{group: group, first: b.first})
			continue
		}
		for j := range b.count {
			packet := r.order[b.first+j]
			center := r.spheres[packet]
			if !r.cur.frustum.contains(center) {
				continue
			}
			z := ctx.View.View.Mul4x1(mgl32.Vec4{center[0], center[1], center[2], 1})[2]
			draws = append(draws, transparentDraw{0, z, int(packet), group, b.first + j})
		}
	}
	if len(draws) == 0 && !volumes {
		r.transparent = draws
		return nil
	}
	// A visible translucent mesh and billboards share one order. Keep
	// explicit billboard layers above and below layer-zero geometry.
	// Negative groups refer to runs in the packed billboard stream.
	n := len(ctx.Packet.Billboards)
	if n > 0 {
		for run, q := range r.quadRuns {
			if q.view != ctx.ViewIndex {
				continue
			}
			for j := range q.size {
				at := q.first + j
				pos := r.quadLayers[at]
				draws = append(draws, transparentDraw{pos.layer, pos.z, len(ctx.Packet.Instances) + int(at), -1 - run, at})
			}
		}
	}
	if volumes {
		var err error
		if draws, err = r.addPlumes(ctx, draws); err != nil {
			return err
		}
	}
	r.transparent = draws
	if len(draws) == 0 {
		return nil
	}
	if !layered && !traced && !volumes && !r.cur.taa.layers.split {
		if ok, err := r.resident.mixed.encode(r, ctx, draws); err != nil || ok {
			return err
		}
	}
	slices.SortFunc(draws, func(a, b transparentDraw) int {
		return cmp.Or(cmp.Compare(a.layer, b.layer), cmp.Compare(a.depth, b.depth), cmp.Compare(a.packet, b.packet))
	})
	layers := &r.cur.taa.layers
	cuts := layers.divide(r, ctx, draws)
	capture := 0
	c := ctx.Cmds
	c.BeginPass(r.viewPass(ctx))
	c.SetBindGroup(0, ctx.FrameGroup)
	c.SetBindGroup(1, r.cur.transparentGroup)
	var bound gfx.PipelineID
	shared := r.cur.transparentGroup // in group 1
	share := func(g gfx.BindGroupID) {
		if g != shared {
			c.SetBindGroup(1, g)
			shared = g
		}
	}
	snapshots := 0
	for i := 0; i < len(draws); {
		d := draws[i]
		count := uint32(1)
		i++
		refract := false
		if layered && d.group >= 0 {
			m, ok := r.material(r.blended[d.group].material)
			refract = ok && m.refractive
		}
		refresh := refract && i > 1 && snapshots < maxTransmissionLayers-1
		if refresh || i-1 == cuts[capture] {
			c.EndPass()
			ctx.ColorLoad, ctx.DepthLoad = gfx.LoadKeep, gfx.LoadKeep
			if i-1 == cuts[capture] {
				capture++
				if err := r.captureTemporalLayer(ctx, &layers.panes[capture].below); err != nil {
					return err
				}
			}
			if refresh {
				if err := r.prepareTransmission(ctx); err != nil {
					return err
				}
				snapshots++
			}
			c.BeginPass(r.viewPass(ctx))
			c.SetBindGroup(0, ctx.FrameGroup)
			c.SetBindGroup(1, r.cur.transparentGroup)
			shared = r.cur.transparentGroup
			bound = 0
		}
		for (!refract || snapshots >= maxTransmissionLayers-1) && i != cuts[capture] && i < len(draws) && draws[i].group == d.group && draws[i].first == d.first+count {
			count++
			i++
		}
		if d.group <= plumeGroup {
			c.EndPass()
			ctx.ColorLoad, ctx.DepthLoad = gfx.LoadKeep, gfx.LoadKeep
			if err := r.drawPlume(ctx, plumeGroup-d.group); err != nil {
				return err
			}
			c.BeginPass(r.viewPass(ctx))
			c.SetBindGroup(0, ctx.FrameGroup)
			c.SetBindGroup(1, r.cur.transparentGroup)
			bound = 0
			continue
		}
		if d.group < 0 {
			run := &r.quadRuns[-1-d.group]
			base := len(r.order) + int(d.first)
			share(r.blendedGroup(r.cur, r.cur.transparentGroup))
			c.SetBindGroup(3, r.looks.sceneGroup(r.cur))
			if err := r.drawQuads(ctx, run, base, count); err != nil {
				c.EndPass()
				return err
			}
			bound = 0
			continue
		}
		b := r.blended[d.group]
		b.first, b.count = d.first, count
		mat, msh, ok := r.batchObjects(b)
		if !ok {
			continue
		}
		key := r.dispersed(r.sceneKey(r.materialShape(msh, mat.lit, b), false), mat, b.mirrored)
		pipe, ok, failed := r.readyFor(key, b.mirrored)
		if failed {
			if pipe, ok, _ = r.readyFor(r.sceneKey(msh.layout(errorKey(false)), false), b.mirrored); ok {
				r.stats.Shaders.ErrorDraws++
			}
		}
		if !ok {
			r.stats.SkippedDraws++
			continue
		}
		if pipe != bound {
			c.SetPipeline(pipe)
			bound = pipe
		}
		share(r.groupFor(r.cur, mat, r.cur.transparentGroup))
		c.SetBindGroup(2, mat.colorGroup(failed))
		if r.resident.indirect(b) {
			r.drawBatch(b, msh, drawCulled)
		} else {
			r.drawBatch(b, msh, drawDirect)
		}
	}
	c.EndPass()
	ctx.ColorLoad, ctx.DepthLoad = gfx.LoadKeep, gfx.LoadKeep
	return nil
}

const sortTileSize = 1024

// Both camera sort schedules use five storage bindings and a shared tile
// of vec4<u32> keys. Check the full source binding, including spare
// capacity, as the shader addresses the packed stream in 32-bit words.
func (r *Renderer) cameraSortSupported() bool {
	return r.dev.Caps().Backend.DesktopCompute() &&
		r.limits.MaxStorageBuffersPerShaderStage >= 5 &&
		r.limits.MaxComputeWorkgroupStorageSize >= sortTileSize*16 &&
		r.limits.MaxComputeWorkgroupsPerDimension > 0 &&
		uint64(r.instCap)*instanceStride <= r.cullLimit() &&
		uint64(r.instCap)*(instanceStride/4) <= 1<<32 &&
		r.checkWorkgroup("camera sort", casterLanes, 1) == nil
}

// Layer zero interleaves with meshes. Other billboard layers can be
// ordered around the entire GPU draw without reading its depths back.
func (s *residentInstances) singleBlend(r *Renderer, p *gfx.FramePacket) bool {
	if len(p.Volumes) > 0 {
		return false // a volume may lie between the instances
	}
	found := false
	for _, b := range r.batches {
		if mat, ok := r.material(b.material); ok && mat.blend && !b.shadowOnly {
			// The vertex binding starts at this batch and the indirect draw
			// always uses firstInstance zero, even after a multi-tile merge.
			if mat.refractive || found || b.count < gpuCasterMinBatch || !r.cameraSortSupported() {
				return false
			}
			if uint64(b.first)+uint64(b.count) > uint64(r.instCap) ||
				(uint64(b.count)+casterLanes-1)/casterLanes > r.limits.MaxComputeWorkgroupsPerDimension {
				return false
			}
			for i := range p.Billboards {
				if p.Billboards[i].Layer == 0 {
					return false
				}
			}
			found = true
		}
	}
	return found
}

func (s *residentInstances) ensureSort(r *Renderer, n, block uint32) bool {
	if s.sortPipe == 0 {
		if err := r.computePipelines("camera_sort_compute.wgsl", "trogon.camera.sort", []gfx.BindGroupLayoutID{s.stream.layout}, map[string]*gfx.PipelineID{"cs_sorted": &s.sortPipe}); err != nil {
			s.sortFailed = true
			r.log.Warn("render: using CPU transparency order", "err", err)
			return false
		}
	}
	if n > sortTileSize && s.mergePipe == 0 {
		if err := r.computePipelines("camera_sort_compute.wgsl", "trogon.camera.merge", []gfx.BindGroupLayoutID{s.stream.layout}, map[string]*gfx.PipelineID{"cs_merge": &s.mergePipe}); err != nil {
			s.sortFailed = true
			r.log.Warn("render: using CPU transparency merge", "err", err)
			return false
		}
	}
	s.sortCount, s.sortBlock = n, block
	s.sortActive = true
	return true
}

// Each tile is a complete bitonic sort. Merge adjacent runs, doubling
// their length each pass. The final pass expands the sorted indices to
// full vertex records. A single tile expands in the sort itself.
func (s *residentInstances) dispatchSort(r *Renderer, group gfx.BindGroupID) {
	dispatch := func(pipe gfx.PipelineID, x, y uint32) {
		c := &r.cmds
		c.BeginCompute()
		c.SetPipeline(pipe)
		c.SetBindGroup(0, group)
		c.Dispatch(x, y, 1)
		c.EndPass()
		s.stats.Dispatches++
	}
	tiles := (s.sortCount + sortTileSize - 1) / sortTileSize
	dispatch(s.sortPipe, tiles, 1)
	if tiles == 1 {
		return
	}
	// Grid height encodes the run width in tiles, avoiding a uniform
	// allocation and upload per stage. Both axes stay within the
	// camera culling limit of ceil(count/64) workgroups.
	for width := uint32(1); ; width *= 2 {
		row := width * casterLanes
		dispatch(s.mergePipe, (s.sortCount+row-1)/row, width)
		if width >= tiles {
			break
		}
	}
}
