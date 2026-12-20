package render

import (
	"errors"

	"github.com/trogonengine/core/contracts/gfx"
)

// DecalChannels selects which parts of a projector's material contribute
// to its shading. The box, angle, tint and opacity always apply.
type DecalChannels uint8

// These bits are encoded exactly as a float in DecalOut.params.w.
const (
	DecalBaseColor DecalChannels = 1 << iota
	DecalNormal
	DecalMetallic
	DecalRoughness
	DecalOcclusion
	DecalEmissive
	DecalAll = DecalBaseColor | DecalNormal | DecalMetallic | DecalRoughness | DecalOcclusion | DecalEmissive
)

// SetDecalChannels chooses material inputs per projector without duplicating
// materials. A nil selector enables all inputs. Omitted inputs use the
// projector tint, geometric normal, zero metal, full roughness, unoccluded
// ambient and no emission. This does not edit the receiving mesh's material.
// Call between frames. The selector runs on the render thread.
func (r *Renderer) SetDecalChannels(selectChannels func(gfx.Decal) DecalChannels) error {
	if r.closed {
		return gfx.ErrClosed
	}
	if r.inFrame {
		return errors.New("render: SetDecalChannels inside a frame")
	}
	r.invalidateResident()
	r.decals.channels = selectChannels
	return nil
}

// DecalFilter restricts a set of decals to selected visible mesh instances.
// A nil Projector selects every decal. A nil Receiver disables filtering.
// The predicates run on the render thread and must not modify the renderer
// or packet, or depend on invocation order.
type DecalFilter struct {
	Projector func(gfx.Decal) bool
	Receiver  func(view int, instance gfx.Instance) bool
}

// SetDecalFilter replaces the active filter between frames. Filtering costs
// an additional depth pass per view with decals. Clear the filter with
// DecalFilter{} to retire the extra targets and restore ordinary projection.
func (r *Renderer) SetDecalFilter(filter DecalFilter) error {
	if r.closed {
		return gfx.ErrClosed
	}
	if r.inFrame {
		return errors.New("render: SetDecalFilter inside a frame")
	}
	if filter.Receiver == nil {
		filter = DecalFilter{}
		for i := range r.views {
			r.views[i].receivers.release(r)
		}
	}
	r.invalidateResident()
	r.decals.filter = filter
	return nil
}

type receiverTargets struct {
	depth gfx.TextureID
	group gfx.BindGroupID
}

func (t *receiverTargets) release(r *Renderer) {
	if t.group != 0 {
		r.Defer(t.group.Resource())
	}
	if t.depth != 0 {
		r.Defer(t.depth.Resource())
	}
	*t = receiverTargets{}
}

func (r *Renderer) drawReceivers(ctx *gfx.PassContext) error {
	t, c := r.cur, ctx.Cmds
	target := &t.receivers
	if target.depth == 0 {
		depth, err := r.dev.CreateTexture(&gfx.TextureDesc{Label: "decals.receivers", Width: t.bw, Height: t.bh, Format: gfx.DepthFormatDefault, Usage: gfx.TextureRenderTarget | gfx.TextureSampled, Tag: gfx.MemRenderTarget})
		if err != nil {
			return err
		}
		db := decalPassBindings{DecalDepth: t.depth, ReceiverDepth: depth}
		group, err := r.dev.CreateBindGroup(&gfx.BindGroupDesc{Label: "decals.receivers", Layout: r.lay.decalPass, Entries: db.entries()})
		if err != nil {
			r.Defer(depth.Resource())
			return err
		}
		*target = receiverTargets{depth: depth, group: group}
	}
	c.BeginPass(gfx.RenderPassDesc{Label: "decals.receivers", HasDepth: true, Width: ctx.Width, Height: ctx.Height,
		Depth: gfx.DepthAttachment{Target: target.depth, Load: gfx.LoadClear, Clear: gfx.DepthClearReverseZ}})
	c.SetBindGroup(0, ctx.FrameGroup)
	c.SetBindGroup(1, t.litGroup)
	// Depth-only batches may merge unrelated materials. Split the original
	// colour batches into runs and preserve packed instance indices.
	for _, b := range r.batches {
		m, msh, ok := r.batchObjects(b)
		if !ok || m.blend || !r.batchInView(b, t) {
			continue
		}
		start, end := b.first, b.first+b.count
		bound := false
		for i := start; i <= end; i++ {
			if i < end && r.decals.filter.Receiver(ctx.ViewIndex, ctx.Packet.Instances[r.order[i]]) {
				continue
			}
			if i > start {
				if !bound {
					pipe, ok, failed := r.readyFor(msh.key(m.depthKey(b.fading), b), b.mirrored)
					if failed {
						c.EndPass()
						return errBuiltinFailed
					}
					if !ok {
						r.stats.SkippedDraws++
						break
					}
					c.SetPipeline(pipe)
					c.SetBindGroup(2, m.group)
					bound = true
				}
				b.first, b.count = start, i-start
				r.drawBatch(b, msh, drawDirect)
			}
			start = i + 1
		}
	}
	c.EndPass()
	return nil
}
