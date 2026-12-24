package render

import (
	"errors"

	"github.com/go-gl/mathgl/mgl32"

	"github.com/trogonengine/core/contracts/gfx"
)

// errBuiltinFailed is returned when a built-in pipeline does not build:
// the renderer's own WGSL failed on this device.
var errBuiltinFailed = errors.New("render: a built-in pipeline failed to build; see the log")

// batchObjects returns a batch's material and mesh; ok is false when
// either was destroyed since the packet was extracted (skipped, as a stale
// handle is, §5.2).
func (r *Renderer) batchObjects(b batch) (*material, *mesh, bool) {
	m, ok := r.material(b.material)
	if !ok {
		return nil, nil, false
	}
	msh, ok := r.meshes.Get(meshHandle(b.mesh))
	if !ok {
		return nil, nil, false
	}
	return m, msh, true
}

// drawMode is how drawBatch draws the instances the cull pass culled.
type drawMode uint8

const (
	drawDirect drawMode = iota // every triangle of the batch's level
	drawCulled                 // the meshlets the view's cull kept
	drawLate                   // only those the late phase added (and nothing else)
)

// drawBatch binds a batch's buffers and draws it. Culled instances are
// drawn with their compacted indices, one indirect draw each.
func (r *Renderer) drawBatch(b batch, m *mesh, mode drawMode) {
	c := &r.cmds
	culled := mode != drawDirect && b.job >= 0 && r.cull.active
	if mode == drawLate && !culled {
		return // drawn by the first phase
	}
	r.bindShape(b, m)
	c.SetVertexBuffer(0, m.vbuf, 0)
	if b.cameraSlot&cameraLODFlag != 0 {
		r.resident.levels.draw(r, b, m, mode == drawDirect)
		return
	}
	if mode == drawCulled && r.resident.indirect(b) {
		s := &r.resident.stream
		c.SetVertexBuffer(1, s.out, uint64(b.first)*instanceStride)
		c.SetIndexBuffer(m.ibuf, gfx.IndexUint32, 0)
		c.DrawIndexedIndirect(s.args, uint64(b.cameraSlot-1)*casterDrawBytes)
		return
	}
	if culled {
		base := uint32(b.job)
		if mode == drawLate {
			base += r.cull.nJobs
		}
		c.SetIndexBuffer(r.cull.out, gfx.IndexUint32, 0)
		switch {
		case r.cull.multiDraw:
			c.SetVertexBuffer(1, r.instBuf, 0)
			c.MultiDrawIndexedIndirect(r.cull.args, uint64(base)*20, b.count)
		case r.cull.firstInstance:
			c.SetVertexBuffer(1, r.instBuf, 0)
			for k := range b.count {
				c.DrawIndexedIndirect(r.cull.args, uint64(base+k)*20)
			}
		default: // the instance buffer bound at each instance
			for k := range b.count {
				c.SetVertexBuffer(1, r.instBuf, uint64(b.first+k)*instanceStride)
				c.DrawIndexedIndirect(r.cull.args, uint64(base+k)*20)
			}
		}
		return
	}
	r.drawRange(b, m, r.instBuf)
}

func (r *Renderer) drawRange(b batch, m *mesh, buf gfx.BufferID) {
	c := &r.cmds
	c.SetVertexBuffer(1, buf, uint64(b.first)*instanceStride)
	c.SetIndexBuffer(m.ibuf, gfx.IndexUint32, 0)
	s := batchRange(b, m)
	c.DrawIndexed(s.Count+b.extraIndices, b.count, s.First, 0, 0)
}

func batchRange(b batch, m *mesh) gfx.IndexRange {
	s := m.submeshes[b.submesh]
	if int(b.lod) < len(m.levels) {
		l := m.levels[b.lod]
		s = gfx.IndexRange{First: l.first, Count: l.count}
	}
	return s
}

// drawCasters draws the shadow casters of a shadow map whose view and
// projection is vp with the depth-only shadow programs; the frame and
// shadow-pass groups are bound by the caller. An instance whose bounding
// sphere is outside the map's sides or beyond its far plane can be left out
// (the near plane is not tested: casters between the light and the map
// may be clamped onto it). For a light's map, reach is the light's position
// and range: an instance whose sphere does not meet that sphere is left
// out too, which the planes of a wide cone miss for large far instances.
// reach is zero for the sun. skip is the channels the light is not in.
func (r *Renderer) drawCasters(vp mgl32.Mat4, reach mgl32.Vec4, skip uint8, gpu bool) {
	planes := casterPlanes(vp)
	c := &r.cmds
	var bound gfx.PipelineID
	for _, b := range r.depthBatches {
		m, msh, ok := r.batchObjects(b)
		if !ok || m.noCast {
			continue
		}
		clip := b.fading || r.cfg.VirtualShadows && reach[3] > 0 || r.cfg.VirtualSunShadows && reach[3] == 0
		pipe, ok, _ := r.ready(r.meshKey(msh, m.casterKey(clip), b))
		if !ok {
			r.stats.SkippedDraws++
			continue
		}
		indirect := gpu && b.casterSlot != 0
		var submitted, gap uint32
		runs := r.casters.runs[:0]
		if !indirect {
			// Keep the gap policy unchanged. Clip at most 256 extra
			// triangles between visible casters within a run. Leading and
			// trailing gaps are always culled.
			limit := uint32(768) / max(1, batchRange(b, msh).Count)
			if skip != 0 {
				limit = 0 // an instance in a gap may be one to leave out
			}

			for k := range b.count {
				if skip != 0 && r.instData[int(b.first+k)*instanceStride+channelByte]|skip == 255 {
					gap++
					continue
				}
				if s := r.spheres[r.order[b.first+k]]; !planes.inside(s) || !reaches(s, reach) {
					gap++
					continue
				}
				if gap > limit || len(runs) == 0 {
					runs = append(runs, casterRun{first: b.first + k})
					gap = 0
				}
				runs[len(runs)-1].count += gap + 1
				submitted += gap + 1
				gap = 0
			}
			r.casters.runs = runs
			r.stats.CulledCasters += uint64(b.count-submitted) * (1 + uint64(b.extraParts))
			if submitted == 0 {
				continue
			}
		}
		if pipe != bound {
			c.SetPipeline(pipe)
			bound = pipe
		}
		c.SetBindGroup(2, m.group)
		r.bindShape(b, msh)
		c.SetVertexBuffer(0, msh.vbuf, 0)
		if indirect {
			c.SetVertexBuffer(1, r.gpuCasters.out, uint64(b.first)*instanceStride)
			c.SetIndexBuffer(msh.ibuf, gfx.IndexUint32, 0)
			c.DrawIndexedIndirect(r.gpuCasters.args, uint64(b.casterSlot-1)*casterDrawBytes)
			continue
		}
		if b.cameraSlot&cameraLODFlag != 0 {
			// Preserve light-volume rejection while retaining the original
			// slot indices addressed by the per-instance LOD commands.
			for _, run := range runs {
				part := b
				part.cameraSlot += run.first - b.first
				part.count = run.count
				r.resident.levels.draw(r, part, msh, true)
			}
			continue
		}
		if len(runs) > 1 {
			if first, ok := r.compactCasters(submitted); ok {
				b.first, b.count = first, submitted
				r.drawRange(b, msh, r.casters.buf)
				continue
			}
		}
		for _, run := range runs {
			b.first, b.count = run.first, run.count
			r.drawRange(b, msh, r.instBuf)
		}
	}
}

type casterFrustum [5]struct {
	normal         mgl32.Vec3
	offset, length float32
}

// casterPlanes returns the side and far planes of a reverse-Z view and
// projection, inside where dot(xyz, p) + w >= 0.
func casterPlanes(m mgl32.Mat4) casterFrustum {
	r0, r1, r2, r3 := m.Row(0), m.Row(1), m.Row(2), m.Row(3)
	// Keep the original plane coefficients for the boundary comparison.
	// Their lengths are constant across all instances in this shadow pass.
	var planes casterFrustum
	for i, p := range [5]mgl32.Vec4{r3.Add(r0), r3.Sub(r0), r3.Add(r1), r3.Sub(r1), r2} {
		planes[i].normal = p.Vec3()
		planes[i].offset = p[3]
		planes[i].length = planes[i].normal.Len()
	}
	return planes
}

// batchInView reports whether any of the batch's instances has its bounding
// sphere inside the view's frustum (its sides, near and any far plane). A
// batch wholly outside would draw nothing after the cull pass; leaving it
// out saves its draw.
func (r *Renderer) batchInView(b batch, t *viewTargets) bool {
	if b.shadowOnly {
		return false
	}
	return r.batchIntersects(b, &t.frustum)
}

// A probe has six independent frusta. Keep direct probe draws independent
// of the primary camera's shadowOnly classification.
func (r *Renderer) batchIntersects(b batch, frustum *instanceCamera) bool {
	if r.resident.indirect(b) {
		return true
	}
	for k := range b.count {
		s := r.spheres[r.order[b.first+k]]
		if frustum.contains(s) {
			return true
		}
	}
	return false
}

// reaches is false when reach is a light's sphere (xyz position, w range)
// that the sphere s does not meet; it is true for a zero reach.
func reaches(s, reach mgl32.Vec4) bool {
	if reach[3] <= 0 {
		return true
	}
	dx, dy, dz := s[0]-reach[0], s[1]-reach[1], s[2]-reach[2]
	r := s[3] + reach[3]
	return dx*dx+dy*dy+dz*dz <= r*r
}

// inside is false when the sphere (xyz centre, w radius) is wholly
// outside one of the planes.
func (planes *casterFrustum) inside(s mgl32.Vec4) bool {
	for i := range planes {
		p := &planes[i]
		if p.normal[0]*s[0]+p.normal[1]*s[1]+p.normal[2]*s[2]+p.offset < -s[3]*p.length {
			return false
		}
	}
	return true
}

// drawDepth matches the material's colour pass winding and coverage.
func (r *Renderer) drawDepth(mode drawMode) {
	c := &r.cmds
	var bound gfx.PipelineID
	for _, b := range r.depthBatches {
		if mode == drawLate && (b.job < 0 || !r.cull.active) {
			continue
		}
		m, msh, ok := r.batchObjects(b)
		if !ok || m.blend || !r.batchInView(b, r.cur) {
			continue
		}
		pipe, ok, _ := r.readyFor(r.meshKey(msh, m.depthKey(b.fading), b), b.mirrored)
		if !ok {
			r.stats.SkippedDraws++
			continue
		}
		if pipe != bound {
			c.SetPipeline(pipe)
			bound = pipe
		}
		c.SetBindGroup(2, m.group)
		r.drawBatch(b, msh, mode)
	}
}

// shadowPass renders the sun's cascades and the shadowed spot lights of
// the view into the shadow atlas (decision 0017, option A).
type shadowPass struct{ r *Renderer }

func (shadowPass) Name() string     { return "shadows" }
func (shadowPass) OwnTargets() bool { return true }

func (p shadowPass) Encode(ctx *gfx.PassContext) error {
	r, t := p.r, p.r.cur
	// Clear the previous view's shadow layers even for a sky-only
	// camera when the fog still samples them.
	if len(r.batches) == 0 && r.frame.FogColor[3] <= 0 {
		return nil
	}
	base := r.cfg.Cascades
	if r.cfg.VirtualSunShadows {
		r.splitSunPages(t)
	}
	conditionalClear, err := r.conditionalPages(ctx, t)
	if err != nil {
		return err
	}
	var preserve uint32
	var clearPage gfx.PipelineID
	if r.cfg.VirtualShadows {
		preserve, clearPage = r.shadowPageClears(t)
	}
	if r.cfg.VirtualSunShadows {
		bits, pipe := r.sunPageClears(t)
		preserve |= bits
		if pipe != 0 {
			clearPage = pipe
		}
	}
	var cleared uint32
	write := func(layer int) error {
		conditional := -1
		if conditionalClear != 0 {
			conditional = r.gpuCasters.pages.commands[layer]
		}
		cache := &r.shadowCache
		entry := &cache.layers[layer]
		if conditional < 0 && entry.holds(t, layer) {
			cache.stats.Reused++
			return nil
		}
		if conditional < 0 {
			cache.stats.Rendered++
		}
		var sp gpuShadowPass
		sp.ViewProj = t.shadowVP[layer]
		sp.Reach = t.shadowReach[layer]
		depth := gfx.DepthAttachment{Target: r.shared.shadowMap, Layer: uint32(layer), Clear: gfx.DepthClearReverseZ}
		uniform, group := t.shadowTarget(layer)
		if layer >= moonStart {
			depth.Layer = r.shadowLayers() + uint32(layer-moonStart)
		} else if layer >= sunPageStart || r.cfg.VirtualShadows && layer >= base {
			page, size := uint32(layer-base), r.localPageSize()
			depth.Layer = uint32(base) + page/4
			if layer >= sunPageStart {
				page = uint32(layer - sunPageStart)
				depth.Layer = page / 4
			}
			bit := uint32(1) << depth.Layer
			if (cleared|preserve)&bit != 0 {
				depth.Load = gfx.LoadKeep
			}
			cleared |= bit
			sp.Tile = mgl32.Vec4{float32((page & 1) * size), float32((page >> 1 & 1) * size), float32(size), float32(r.cfg.ShadowSize)}
		}
		if conditional >= 0 {
			depth.Load = gfx.LoadKeep
		}
		// Conditional maps already have matching projections. Resize or a
		// change of owning view can still replace the uniform buffer.
		if conditional < 0 || entry.uniform != uniform {
			sp.Encode(r.smallData[:gpuShadowPassSize])
			if err := r.dev.WriteBuffer(uniform, 0, r.smallData[:gpuShadowPassSize]); err != nil {
				return err
			}
		}
		c := ctx.Cmds
		skip := t.shadowSkip[layer]
		gpu := skip == 0 && layer < moonStart && r.dispatchCasters(ctx, t, layer, conditional)
		c.BeginPass(gfx.RenderPassDesc{HasDepth: true, Depth: depth})
		c.SetBindGroup(0, ctx.FrameGroup)
		c.SetBindGroup(1, group)
		if conditional >= 0 {
			c.SetPipeline(conditionalClear)
			c.DrawIndirect(r.gpuCasters.pages.args, uint64(conditional)*pageArgumentBytes)
		} else if preserve&(1<<depth.Layer) != 0 {
			c.SetPipeline(clearPage)
			c.Draw(6, 1, 0, 0)
		}
		skipped := r.stats.SkippedDraws
		r.drawCasters(t.shadowVP[layer], t.shadowReach[layer], skip, gpu)
		*entry = shadowLayer{vp: sp.ViewProj, reach: sp.Reach, skip: skip, uniform: uniform, valid: cache.enabled && skipped == r.stats.SkippedDraws}
		c.EndPass()
		return nil
	}
	for k := range r.sunPageCount(t) {
		if err := write(r.sunPageLayer(k)); err != nil {
			return err
		}
	}
	for k := range t.slots {
		if err := write(r.localShadowLayer(t, k)); err != nil {
			return err
		}
	}
	for k := range t.moon.cascades {
		if err := write(moonStart + k); err != nil {
			return err
		}
	}
	return nil
}

// depthPrepass fills the view's depth before ambient occlusion and the
// opaque pass, which then tests for equal depth without writing. With
// occlusion culling it draws in two phases: what the view drew last
// frame, then what the depth pyramid of that shows is visible too.
type depthPrepass struct{ r *Renderer }

func (depthPrepass) Name() string     { return "depth-prepass" }
func (depthPrepass) OwnTargets() bool { return true }

func (p depthPrepass) Encode(ctx *gfx.PassContext) error {
	r, t := p.r, p.r.cur
	if r.oceanRegistered {
		if err := r.captureWater(ctx); err != nil {
			return err
		}
	}
	c := ctx.Cmds
	c.BeginPass(gfx.RenderPassDesc{HasDepth: true, Width: ctx.Width, Height: ctx.Height,
		Depth: gfx.DepthAttachment{Target: ctx.DepthTarget, Load: ctx.DepthLoad, Clear: gfx.DepthClearReverseZ}})
	c.SetBindGroup(0, ctx.FrameGroup)
	c.SetBindGroup(1, t.litGroup)
	r.drawDepth(drawCulled)
	c.EndPass()
	ctx.DepthLoad = gfx.LoadKeep
	if !r.cull.active || !t.occ.on {
		t.occ.valid = false
		return nil
	}
	r.encodeOcclusion(ctx, t)
	c.BeginPass(gfx.RenderPassDesc{Label: "depth-prepass.late", HasDepth: true, Width: ctx.Width, Height: ctx.Height,
		Depth: gfx.DepthAttachment{Target: ctx.DepthTarget, Load: gfx.LoadKeep}})
	c.SetBindGroup(0, ctx.FrameGroup)
	c.SetBindGroup(1, t.litGroup)
	r.drawDepth(drawLate)
	c.EndPass()
	return nil
}

// ssaoPass computes screen-space ambient occlusion from the prepass depth
// (decision 0017, option A).
type ssaoPass struct{ r *Renderer }

func (ssaoPass) Name() string     { return "ssao" }
func (ssaoPass) OwnTargets() bool { return true }

func (p ssaoPass) Encode(ctx *gfx.PassContext) error {
	r, t := p.r, p.r.cur
	if !t.aoOn || t.rtOn {
		return nil
	}
	var pipe gfx.PipelineID
	var ok, failed bool
	if ctx.View.Clip == (mgl32.Vec4{}) {
		pipe, ok, failed = r.ready(fullscreenKey(ssaoShader, 0, aoFormat))
	} else {
		pipe, ok, failed = r.optional(fullscreenKey(ssaoShader, ssaoOblique, aoFormat))
	}
	if failed {
		return errBuiltinFailed
	}
	c := ctx.Cmds
	c.BeginPass(gfx.RenderPassDesc{Color: gfx.ColorAttachment{Target: t.ao, Clear: gfx.Color{R: 1, G: 1, B: 1, A: 1}},
		Width: ctx.Width, Height: ctx.Height})
	if ok {
		c.SetPipeline(pipe)
		c.SetBindGroup(0, ctx.FrameGroup)
		c.SetBindGroup(1, t.aoGroup)
		c.Draw(3, 1, 0, 0)
	}
	c.EndPass()
	return nil
}

// opaquePass draws the packet's instances, batched by mesh and material,
// with their materials' shaders. It is registered at [gfx.PassOpaque].
// A material whose shader failed to build draws with the error material;
// one whose pipeline is still building is left out of the frame.
type opaquePass struct{ r *Renderer }

func (opaquePass) Name() string { return "opaque" }

func (p opaquePass) Encode(ctx *gfx.PassContext) error {
	variant := uint32(0)
	if mode := p.r.cur.path.mode; mode != gfx.TracedLightOff {
		variant = pathVariant(mode)
	}
	return p.r.drawOpaque(ctx, variant, false)
}

// drawOpaque draws the opaque batches. A variant of traced lighting applies
// to the materials that have it; with only, others are left out.
func (r *Renderer) drawOpaque(ctx *gfx.PassContext, variant uint32, only bool) error {
	t := r.cur
	if len(r.batches) == 0 {
		return nil
	}
	c := ctx.Cmds
	c.SetBindGroup(0, ctx.FrameGroup)
	c.SetBindGroup(1, t.litGroup)
	var bound gfx.PipelineID
	for i := 0; i < len(r.batches); i++ {
		b := r.batches[i]
		m, msh, ok := r.batchObjects(b)
		if !ok || m.blend || !r.batchInView(b, t) {
			continue
		}
		lit := m.lit
		if variant != 0 {
			if r.pathMaterial(m) {
				lit.Features |= variant
			} else if only {
				continue
			}
		}
		if r.decals.surface.count > 0 && (m.lit.Shader == LitShader || r.decals.surface.graphs[m.lit.Shader] != "") && m.lit.Features&LitUnlit == 0 {
			if err := r.drawSurface(ctx, b, m, msh, lit); err != nil {
				return err
			}
			bound = 0
			continue
		}
		key := r.sceneKey(r.materialShape(msh, lit, b), true)
		if variant == 0 {
			key = r.hair.shaded(r, key, m, b.mirrored)
		}
		if end, ok := r.table.draw(r, i, m, msh, key, &bound); ok {
			i = end - 1
			continue
		}
		pipe, ok, failed := r.readyFor(key, b.mirrored)
		if failed && only {
			continue
		}
		if failed {
			if pipe, ok, _ = r.readyFor(r.sceneKey(msh.layout(errorKey(false)), true), b.mirrored); ok {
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
		c.SetBindGroup(2, m.colorGroup(failed))
		if m.extra != 0 && !failed {
			c.SetBindGroup(3, m.extra)
		}
		r.setRate(c, &b, m)
		r.drawBatch(b, msh, drawCulled)
	}
	return nil
}

// skyPass draws the sky behind the scene when the packet has one.
type skyPass struct{ r *Renderer }

func (skyPass) Name() string     { return "sky" }
func (skyPass) OwnTargets() bool { return true }

func (p skyPass) Encode(ctx *gfx.PassContext) error {
	r, t := p.r, p.r.cur
	if t.air.on {
		return r.drawSkyAir(ctx, t)
	}
	if !r.shared.envReady || ctx.Packet.Environment.IBL == nil && ctx.Packet.Environment.Sky == (gfx.Sky{}) {
		return nil
	}
	key := skyKey()
	plain := r.skyAdds() && ctx.Packet.Environment.Daylight.SunRadius <= 0
	if plain {
		// The capture has the clouds and lights in it that later passes draw.
		key.Shader = plainSkyShader
		_, plain, _ = r.optional(r.sceneKey(key, false))
	}
	if !plain {
		key = skyKey()
	}
	pipe, ok, failed := r.ready(r.sceneKey(key, false))
	if failed {
		return errBuiltinFailed
	}
	if !ok {
		return nil
	}
	c := ctx.Cmds
	c.BeginPass(r.viewPass(ctx))
	c.SetPipeline(pipe)
	c.SetBindGroup(0, ctx.FrameGroup)
	if !plain {
		c.SetBindGroup(1, t.litGroup)
	}
	c.Draw(3, 1, 0, 0)
	c.EndPass()
	ctx.ColorLoad, ctx.DepthLoad = gfx.LoadKeep, gfx.LoadKeep
	return nil
}

// skyAdds reports whether passes after the sky add to it what its capture
// has already.
func (r *Renderer) skyAdds() bool { return r.clouds.on || r.optics.on || r.aurora.on }

// bloomPass builds the view's bloom chain from its HDR image: down to
// ever smaller levels, then back up, each level added into the next
// larger. Tone mapping mixes level 0 in.
type bloomPass struct{ r *Renderer }

func (bloomPass) Name() string     { return "bloom" }
func (bloomPass) OwnTargets() bool { return true }

func (p bloomPass) Encode(ctx *gfx.PassContext) error {
	r, t := p.r, p.r.cur
	if !t.bloomOn {
		return nil
	}
	first, ok1, f1 := r.ready(bloomDownKey(true))
	down, ok2, f2 := r.ready(bloomDownKey(false))
	up, ok3, f3 := r.ready(bloomUpKey())
	if f1 || f2 || f3 {
		return errBuiltinFailed
	}
	c := ctx.Cmds
	if !ok1 || !ok2 || !ok3 {
		// Not built yet: a black level 0 adds nothing.
		c.BeginPass(gfx.RenderPassDesc{Color: gfx.ColorAttachment{Target: t.bloom[0], Load: gfx.LoadClear}})
		c.EndPass()
		return nil
	}
	// The levels the view's size has, each drawn at its size inside the
	// bucket-sized texture.
	for i := range t.bloomN {
		sz := t.bloomUsed[i]
		c.BeginPass(gfx.RenderPassDesc{Label: "bloom.down", Color: gfx.ColorAttachment{Target: t.bloom[i], Load: gfx.LoadClear},
			Width: sz[0], Height: sz[1]})
		if i == 0 {
			c.SetPipeline(first)
		} else {
			c.SetPipeline(down)
		}
		c.SetBindGroup(0, ctx.FrameGroup)
		c.SetBindGroup(1, t.bloomDown[i])
		c.Draw(3, 1, 0, 0)
		c.EndPass()
	}
	for i := t.bloomN - 1; i >= 1; i-- {
		sz := t.bloomUsed[i-1]
		c.BeginPass(gfx.RenderPassDesc{Label: "bloom.up", Color: gfx.ColorAttachment{Target: t.bloom[i-1], Load: gfx.LoadKeep},
			Width: sz[0], Height: sz[1]})
		c.SetPipeline(up)
		c.SetBindGroup(0, ctx.FrameGroup)
		c.SetBindGroup(1, t.bloomUp[i])
		c.Draw(3, 1, 0, 0)
		c.EndPass()
	}
	return nil
}

// tonemapPass maps the HDR image to the view's output: exposure, then
// ACES (Narkowicz's fit), sRGB-encoded in the shader when the output
// format does not do it.
type tonemapPass struct{ r *Renderer }

func (tonemapPass) Name() string     { return "tonemap" }
func (tonemapPass) OwnTargets() bool { return true }

func (p tonemapPass) Encode(ctx *gfx.PassContext) error {
	r, t := p.r, p.r.cur
	pipe, ok, failed := r.ready(r.fogLightKey(r.tonemapKey(t.outFormat)))
	if failed {
		return errBuiltinFailed
	}
	if !ok {
		return nil // the output is cleared instead; the frame is incomplete
	}
	c := ctx.Cmds
	group, hud := t.postGroup, t.hudGroup
	if t.volume.pipe != 0 {
		c.BeginPass(gfx.RenderPassDesc{Label: "atmosphere", Color: gfx.ColorAttachment{Target: t.volume.air, Load: gfx.LoadClear},
			Width: (t.w + 1) / 2, Height: (t.h + 1) / 2})
		c.SetPipeline(t.volume.pipe)
		c.SetBindGroup(0, ctx.FrameGroup)
		c.SetBindGroup(1, t.postGroup)
		c.Draw(3, 1, 0, 0)
		c.EndPass()
		group, hud = t.volume.post, t.volume.hud
		if h := t.volume.filter; h != nil && h.pipe != 0 {
			h.encode(ctx, t.w, t.h)
			dst := &h.frames[h.write]
			group, hud = dst.post, dst.hud
		}
	}
	if err := r.drawLook(ctx, t); err != nil {
		return err
	}
	lensPipe, lensGroup, lens, err := r.lensPost(t)
	if err != nil {
		return err
	}
	if t.surface && r.hud.scale > 0 {
		group = hud
	}
	if lens {
		group = lensGroup
		if !r.spatial() {
			pipe = lensPipe
		}
	}
	if r.spatial() {
		input, ready, failed := r.ready(r.fogLightKey(r.edgeInputKey()))
		if failed {
			return errBuiltinFailed
		}
		if !ready {
			return nil
		}
		var final gfx.BindGroupID
		var scene gfx.TextureID
		width, height := ctx.Width, ctx.Height
		if r.fidelity != nil {
			view, err := r.fidelity.prepare(ctx, t)
			if err != nil {
				return err
			}
			scene, width, height = view.images[0], t.w, t.h
		} else {
			final, err = r.edgeGroup(t)
			if err != nil {
				return err
			}
			scene = t.edges.color
		}
		if lens {
			input = lensPipe
		}
		// Object velocities feed both the HDR lens gather and temporal resolve.
		if r.frame.MotionActive != 0 || t.taa.layers.count != 0 {
			if ok, err := r.drawMotion(ctx, t); err != nil || !ok {
				return err
			}
			if r.frame.Shutter[0] > 0 {
				group, err = r.motionLensGroup(t, lens)
				if err != nil {
					return err
				}
			}
		}
		if t.taa.layers.count != 0 {
			if ok, err := r.gradeTemporalLayers(ctx, t, input, lens); err != nil || !ok {
				return err
			}
		}
		if r.fsr() {
			easu, ok, failed := r.ready(easuKey())
			if failed {
				return errBuiltinFailed
			}
			if !ok {
				return nil
			}
			if err := r.encodeLow(ctx, t, input, group); err != nil {
				return err
			}
			input, group = easu, t.edges.upscale
		}
		target := scene
		if !r.fsr() {
			target = t.gradeInto(scene)
		}
		c.BeginPass(gfx.RenderPassDesc{Label: "aa.scene", Color: gfx.ColorAttachment{Target: target, Load: gfx.LoadClear}, Width: width, Height: height})
		c.SetPipeline(input)
		c.SetBindGroup(0, ctx.FrameGroup)
		c.SetBindGroup(1, group)
		if !r.fsr() {
			t.bindSamples(c)
		}
		c.Draw(3, 1, 0, 0)
		c.EndPass()
		if !r.fsr() {
			if err := r.drawStyle(ctx, t, scene); err != nil {
				return err
			}
		}
		group = final
		if r.temporal() {
			ready, err := r.resolveTemporal(ctx, t, &group)
			if err != nil || !ready {
				return err
			}
		}
	}
	style := gfx.BindGroupID(0)
	if s := &t.look.style; s.print || s.on() && !r.spatial() {
		if !r.spatial() {
			if !lens {
				if pipe, ok, failed = r.ready(r.fogLightKey(r.edgeInputKey())); failed || !ok {
					return errBuiltinFailed
				}
			}
			c.BeginPass(gfx.RenderPassDesc{Label: "style.graded", Color: gfx.ColorAttachment{Target: s.graded.id, Load: gfx.LoadClear}, Width: s.graded.w, Height: s.graded.h})
			c.SetPipeline(pipe)
			c.SetBindGroup(0, ctx.FrameGroup)
			c.SetBindGroup(1, group)
			t.bindSamples(c)
			c.Draw(3, 1, 0, 0)
			c.EndPass()
			if err := r.drawStyle(ctx, t, s.done.id); err != nil {
				return err
			}
			if group, err = r.printGroup(t); err != nil {
				return err
			}
		}
		if pipe, ok, failed = r.ready(r.printKey(t.outFormat)); failed || !ok {
			return errBuiltinFailed
		}
		if style, err = r.styleGroup(t, 6, 0, 0, 0); err != nil {
			return err
		}
	}
	c.BeginPass(gfx.RenderPassDesc{Color: gfx.ColorAttachment{Target: ctx.Color, Load: gfx.LoadClear, Clear: ctx.ClearColor},
		Width: ctx.Width, Height: ctx.Height})
	c.SetPipeline(pipe)
	c.SetBindGroup(0, ctx.FrameGroup)
	c.SetBindGroup(1, group)
	if style != 0 {
		c.SetBindGroup(2, style)
	} else if !r.spatial() {
		t.bindSamples(c)
	}
	c.Draw(3, 1, 0, 0)
	c.EndPass()
	ctx.ColorLoad = gfx.LoadKeep
	return nil
}
