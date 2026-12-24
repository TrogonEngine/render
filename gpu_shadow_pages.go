package render

import (
	"errors"

	"github.com/go-gl/mathgl/mgl32"
	"github.com/trogonengine/core/contracts/gfx"
)

const (
	// Two world boxes per changed caster. Larger bursts fall back to
	// the bounded CPU path rather than growing the upload indefinitely.
	maxPageBoxes         = 2 * 8192
	sunPageStart         = maxCascades + maxShadowPages
	maxShadowProjections = sunPageStart + 4*maxCascades
	pageArgumentBytes    = 32 // one indirect clear and one indirect dispatch
)

type gpuShadowPages struct {
	layout      gfx.BindGroupLayoutID
	pipe        gfx.PipelineID
	group       gfx.BindGroupID
	input, args gfx.BufferID
	data        []byte
	projections [maxShadowProjections]mgl32.Mat4
	commands    [maxShadowProjections]int // command index per layer, -1 for direct updates
	valid       int
	failed      bool
}

func (g *gpuShadowPages) free(r *Renderer) {
	r.Defer(g.group.Resource())
	r.Defer(g.input.Resource())
	r.Defer(g.args.Resource())
	r.Defer(g.pipe.Resource())
	r.Defer(g.layout.Resource())
	*g = gpuShadowPages{}
}

// Deferral starts before instance packing. Do not carry an unchecked atlas
// across a skipped view, e.g. an unavailable surface or a minimized panel.
func (s *shadowCache) beginPageChanges(r *Renderer, p *gfx.FramePacket) {
	if s.deferPages {
		s.invalidate()
	}
	g := &r.gpuCasters
	s.deferPages = s.enabled && g.active != 0 && r.canTestShadowChanges(p)
}

func (r *Renderer) canTestShadowChanges(p *gfx.FramePacket) bool {
	return r.cfg.GPUShadowInvalidation && r.cfg.GPUShadowCulling && !r.cfg.NoShadowCache &&
		len(p.Views) != 0 && !r.gpuCasters.pages.failed && r.dev.Caps().Backend == gfx.BackendVulkan &&
		r.limits.MaxComputeWorkgroupStorageSize >= 256
}

func (g *gpuShadowPages) ensure(r *Renderer, size int) error {
	if len(g.data) >= size {
		return nil
	}
	if g.pipe == 0 {
		desc := layoutPageCompute()
		var err error
		g.layout, err = r.dev.CreateBindGroupLayout(&desc)
		if err != nil {
			return err
		}
		if err = r.computePipelines("page_compute.wgsl", "trogon.page", []gfx.BindGroupLayoutID{g.layout}, map[string]*gfx.PipelineID{"cs_pages": &g.pipe}); err != nil {
			return err
		}
		g.args, err = r.dev.CreateBuffer(&gfx.BufferDesc{Label: "page.args", Size: maxShadowProjections * pageArgumentBytes, Usage: gfx.BufferStorage | gfx.BufferIndirect | gfx.BufferCopySrc, Tag: gfx.MemInstance})
		if err != nil {
			return err
		}
	}
	r.Defer(g.group.Resource())
	r.Defer(g.input.Resource())
	g.group, g.input, g.valid = 0, 0, 0
	capacity := max(4096, len(g.data))
	for capacity < size {
		capacity *= 2
	}
	capacity = int(min(uint64(capacity), r.cullLimit()))
	var err error
	g.input, err = r.dev.CreateBuffer(&gfx.BufferDesc{Label: "page.changes", Size: uint64(capacity), Usage: gfx.BufferStorage | gfx.BufferCopyDst, Tag: gfx.MemInstance})
	if err != nil {
		return err
	}
	bindings := pageComputeBindings{PageInput: g.input, PageArgs: g.args}
	g.group, err = r.dev.CreateBindGroup(&gfx.BindGroupDesc{Label: "page.compute", Layout: g.layout, Entries: bindings.entries()})
	if err != nil {
		return err
	}
	g.data = make([]byte, capacity)
	return nil
}

func (g *gpuShadowPages) upload(r *Renderer, t *viewTargets, layers []int, boxes []shadowBox) error {
	header := mgl32.Vec4{float32(len(boxes)), float32(r.gpuCasters.active), float32(1 + 5*len(layers))}
	putFloats(g.data, header[:])
	// Reuse plane records between frames. A light moving to a different
	// slot or a buffer growth forces the affected records to be repacked.
	planesDirty := false
	for i, layer := range layers {
		vp := t.shadowVP[layer]
		if i < g.valid && g.projections[i] == vp {
			continue
		}
		planesDirty = true
		g.projections[i] = vp
		for k, p := range casterPlanes(vp) {
			plane := p.normal.Vec4(p.offset)
			putFloats(g.data[(1+5*i+k)*16:], plane[:])
		}
	}
	g.valid = 0
	start := (1 + 5*len(layers)) * 16
	for i, b := range boxes {
		dst := g.data[start+i*32:]
		putFloats(dst, b.center[:])
		putFloats(dst[16:], b.half[:])
	}
	if !planesDirty {
		if err := r.dev.WriteBuffer(g.input, 0, g.data[:16]); err != nil {
			return err
		}
	} else {
		start = 0
	}
	end := (1+5*len(layers))*16 + len(boxes)*32
	if err := r.dev.WriteBuffer(g.input, uint64(start), g.data[start:end]); err != nil {
		return err
	}
	g.valid = len(layers)
	return nil
}

// Stable projections can retain depth or clear and redraw without
// waiting for GPU results. New projections always render in full.
// All views share one atlas. Consume the movement list once, at the first
// shadow pass. Later views see updated layers in command order and either
// reuse matching projections or redraw them. Never overwrite the indirect
// inputs while an earlier pass in the same submission still needs them.
func (r *Renderer) conditionalPages(ctx *gfx.PassContext, t *viewTargets) (gfx.PipelineID, error) {
	s := &r.shadowCache
	if !s.deferPages {
		return 0, nil
	}
	s.deferPages = false
	if len(s.changed) == 0 {
		return 0, nil
	}
	// The GPU tests know nothing of light channels.
	if r.lightExtras.skips {
		s.invalidateMoved()
		return 0, nil
	}
	// Any fallback must still test the staged changes on the CPU.
	defer s.invalidateMoved()
	c := &r.gpuCasters
	g := &c.pages
	if !s.enabled || c.active == 0 || t.cascades+t.slots == 0 {
		return 0, nil
	}
	for _, b := range r.depthBatches {
		if b.casterSlot == 0 {
			if m, _, ok := r.batchObjects(b); !ok || !m.noCast {
				return 0, nil
			}
		}
	}
	// Build one dense list of stable maps. A moving sun projection must
	// not force the local lights back to the CPU, or vice versa.
	var storage [maxShadowProjections]int
	layers := storage[:0]
	for i := range g.commands {
		g.commands[i] = -1
	}
	sun := r.sunPageCount(t)
	for i := range sun + t.slots {
		layer := r.sunPageLayer(i)
		if i >= sun {
			layer = r.localShadowLayer(t, i-sun)
		}
		e := &s.layers[layer]
		if e.holds(t, layer) {
			g.commands[layer] = len(layers)
			layers = append(layers, layer)
		}
	}
	size := (1+5*len(layers))*16 + len(s.changed)*32
	if len(layers) == 0 || uint64(size) > r.cullLimit() || maxShadowProjections*pageArgumentBytes > r.cullLimit() || uint64(len(layers)) > r.limits.MaxComputeWorkgroupsPerDimension {
		return 0, nil
	}
	clearPage, ok, _ := r.ready(shadowClearKey())
	if !ok {
		return 0, nil
	}
	if err := g.ensure(r, size); err != nil {
		g.free(r)
		g.failed = true
		if errors.Is(err, gfx.ErrDeviceLost) {
			return 0, err
		}
		r.log.Warn("render: falling back to CPU shadow projection tests", "err", err)
		return 0, nil
	}
	// A failed bind group must never turn a conditional draw into a
	// direct one after the indirect clear decisions have been queued.
	for i := range sun {
		if !r.ensureCasterGroup(t, r.sunPageLayer(i)) {
			return 0, nil
		}
	}
	for i := range t.slots {
		if !r.ensureCasterGroup(t, r.localShadowLayer(t, i)) {
			return 0, nil
		}
	}
	if err := g.upload(r, t, layers, s.changed); err != nil {
		return 0, err
	}
	ctx.Cmds.BeginCompute()
	ctx.Cmds.SetPipeline(g.pipe)
	ctx.Cmds.SetBindGroup(0, g.group)
	ctx.Cmds.Dispatch(uint32(len(layers)), 1, 1)
	ctx.Cmds.EndPass()
	c.stats.ConditionalPages = uint32(len(layers))
	// Non-dispatched projections include inactive pages from earlier
	// views. Evict them before they can be pinned again.
	for i, command := range g.commands {
		if command < 0 {
			s.layers[i].valid = false
		}
	}
	s.changed = s.changed[:0]
	return clearPage, nil
}

func (r *Renderer) localShadowLayer(t *viewTargets, slot int) int {
	if r.cfg.VirtualShadows {
		return t.pages[slot]
	}
	return r.cascades() + slot
}
