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
	draws := r.transparent[:0]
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
	if len(draws) == 0 {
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
	r.transparent = draws
	slices.SortFunc(draws, func(a, b transparentDraw) int {
		return cmp.Or(cmp.Compare(a.layer, b.layer), cmp.Compare(a.depth, b.depth), cmp.Compare(a.packet, b.packet))
	})
	c := ctx.Cmds
	c.BeginPass(r.viewPass(ctx))
	c.SetBindGroup(0, ctx.FrameGroup)
	c.SetBindGroup(1, r.cur.litGroup)
	var bound gfx.PipelineID
	for i := 0; i < len(draws); {
		d := draws[i]
		count := uint32(1)
		i++
		for i < len(draws) && draws[i].group == d.group && draws[i].first == d.first+count {
			count++
			i++
		}
		if d.group < 0 {
			run := r.quadRuns[-1-d.group]
			base := len(r.order) + int(d.first)
			if err := r.drawQuads(ctx, run.key, base, count); err != nil {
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
		key := r.sceneKey(r.materialShape(msh, mat.lit, b), false)
		pipe, ok, failed := r.readyFor(key, b.mirrored)
		if failed {
			if pipe, ok, _ = r.readyFor(r.sceneKey(errorKey(false), false), b.mirrored); ok {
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
		c.SetBindGroup(2, mat.group)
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

// Keep all layers in one ordering domain. A second material, a second
// draw or interleaved billboards require the global CPU merge above.
func (s *residentInstances) singleBlend(r *Renderer) bool {
	found := false
	for _, b := range r.batches {
		if mat, ok := r.material(b.material); ok && mat.blend && !b.shadowOnly {
			if found || b.count < gpuCasterMinBatch || b.count > 1024 {
				return false
			}
			found = true
		}
	}
	return found
}

func (s *residentInstances) ensureSort(r *Renderer) bool {
	if s.sortPipe == 0 {
		if err := r.computePipelines("camera_sort_compute.wgsl", "trogon.camera.sort", []gfx.BindGroupLayoutID{s.stream.layout}, map[string]*gfx.PipelineID{"cs_sorted": &s.sortPipe}); err != nil {
			s.sortFailed = true
			r.log.Warn("render: using CPU transparency order", "err", err)
			return false
		}
	}
	s.sortActive = true
	return true
}
