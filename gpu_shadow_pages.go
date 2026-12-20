package render

import (
	"errors"

	"github.com/go-gl/mathgl/mgl32"
	"github.com/trogonengine/core/contracts/gfx"
)

const (
	// Two world boxes per changed caster. Larger bursts fall back to
	// the bounded CPU path rather than growing the upload indefinitely.
	maxPageBoxes      = 2 * 8192
	pageArgumentBytes = 32 // one indirect clear and one indirect dispatch
)

type gpuShadowPages struct {
	layout      gfx.BindGroupLayoutID
	pipe        gfx.PipelineID
	group       gfx.BindGroupID
	input, args gfx.BufferID
	data        []byte
	projections [maxShadowPages]mgl32.Mat4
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
	s.deferPages = r.cfg.GPUShadowInvalidation && r.cfg.VirtualShadows && r.cfg.GPUShadowCulling &&
		len(p.Views) == 1 && s.enabled && g.active != 0 && !g.pages.failed &&
		r.dev.Caps().Backend == gfx.BackendVulkan && r.limits.MaxComputeWorkgroupStorageSize >= 256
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
		g.args, err = r.dev.CreateBuffer(&gfx.BufferDesc{Label: "page.args", Size: maxShadowPages * pageArgumentBytes, Usage: gfx.BufferStorage | gfx.BufferIndirect | gfx.BufferCopySrc, Tag: gfx.MemInstance})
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

func (g *gpuShadowPages) upload(r *Renderer, t *viewTargets, boxes []shadowBox) error {
	header := mgl32.Vec4{float32(len(boxes)), float32(r.gpuCasters.active), float32(1 + 5*t.slots)}
	putFloats(g.data, header[:])
	// Reuse plane records between frames. A light moving to a different
	// slot or a buffer growth forces the affected records to be repacked.
	planesDirty := false
	for i, layer := range t.pages[:t.slots] {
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
	start := (1 + 5*t.slots) * 16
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
	end := (1+5*t.slots)*16 + len(boxes)*32
	if err := r.dev.WriteBuffer(g.input, uint64(start), g.data[start:end]); err != nil {
		return err
	}
	g.valid = t.slots
	return nil
}

// Keep the ordinary CPU path for new projections, small caster batches
// and unsupported devices. Stable virtual pages can each retain depth
// or clear and redraw, without waiting for a GPU result on the CPU.
func (r *Renderer) conditionalPages(ctx *gfx.PassContext, t *viewTargets) (gfx.PipelineID, error) {
	s := &r.shadowCache
	if !s.deferPages {
		return 0, nil
	}
	s.deferPages = false
	if len(s.changed) == 0 {
		return 0, nil
	}
	defer s.invalidateMoved() // on successful dispatch only sun layers remain to check
	c := &r.gpuCasters
	g := &c.pages
	size := (1+5*t.slots)*16 + len(s.changed)*32
	if !s.enabled || c.active == 0 || t.slots == 0 || uint64(size) > r.cullLimit() || maxShadowPages*pageArgumentBytes > r.cullLimit() || uint64(t.slots) > r.limits.MaxComputeWorkgroupsPerDimension {
		return 0, nil
	}
	for _, b := range r.depthBatches {
		if b.casterSlot == 0 {
			if m, _, ok := r.batchObjects(b); !ok || !m.noCast {
				return 0, nil
			}
		}
	}
	var used uint64
	for _, layer := range t.pages[:t.slots] {
		e := &s.layers[layer]
		if !e.valid || e.vp != t.shadowVP[layer] || e.reach != t.shadowReach[layer] {
			return 0, nil
		}
		used |= 1 << layer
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
		r.log.Warn("render: falling back to CPU shadow page tests", "err", err)
		return 0, nil
	}
	// Ensure all indirect caster groups exist before scheduling the
	// conditional clears. A later group failure must not allow a direct
	// draw into a retained page.
	for i := range t.cascades {
		if !r.ensureCasterGroup(t, i) {
			return 0, nil
		}
	}
	for _, layer := range t.pages[:t.slots] {
		if !r.ensureCasterGroup(t, layer) {
			return 0, nil
		}
	}
	if err := g.upload(r, t, s.changed); err != nil {
		return 0, err
	}
	ctx.Cmds.BeginCompute()
	ctx.Cmds.SetPipeline(g.pipe)
	ctx.Cmds.SetBindGroup(0, g.group)
	ctx.Cmds.Dispatch(uint32(t.slots), 1, 1)
	ctx.Cmds.EndPass()
	c.stats.ConditionalPages = uint32(t.slots)
	// Unrequested pages are not dispatched. Evict them before they can
	// be pinned again. The sun keeps the normal CPU projection tests.
	for i := r.cfg.Cascades; i < len(s.layers); i++ {
		if used&(1<<i) == 0 {
			s.layers[i].valid = false
		}
	}
	for _, layer := range s.layers[:r.cfg.Cascades] {
		if layer.valid {
			s.testChanged(s.layers[:r.cfg.Cascades])
			break
		}
	}
	s.changed = s.changed[:0]
	return clearPage, nil
}
