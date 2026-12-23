package render

import (
	"fmt"
	"uuid"

	"github.com/trogonengine/core/contracts/gfx"
)

func programLayout(name string) []gfx.VertexBufferLayout {
	v := meshVertexLayout()
	if name == motionShader {
		v[1].Stride = motionStride
		for i := uint32(0); i < 4; i++ {
			v[1].Attributes = append(v[1].Attributes, gfx.VertexAttribute{Location: 10 + i, Offset: instanceStride + i*16, Format: gfx.VertexFloat32x4})
		}
	}
	if name == pickShader || name == pickMaskShader {
		// Picking has no reflection probe: its code takes the probe's
		// location, leaving 13 for the extra mesh attributes.
		for i, a := range v[1].Attributes {
			if a.Location == 9 {
				v[1].Attributes[i].Offset = 88
			}
		}
	}
	return v
}

// pickKey is the pipeline that writes the packet indices of a batch.
func (r *Renderer) pickKey(m *material, msh *mesh, b batch) gfx.PipelineKey {
	k := m.depthKey(false)
	k.Shader = pickShader
	if m.mask || m.blend {
		k.Shader = pickMaskShader
	}
	k.ColorFormat = gfx.FormatRGBA8Unorm
	return r.meshKey(msh, k, b)
}

// ReadIDs redraws the prepared batches with independent depth. Only per-instance
// LOD draws reuse camera commands to match the geometry shown in the view.
func (r *Renderer) ReadIDs(p *gfx.FramePacket) (*gfx.IDBuffer, error) {
	return r.ReadIDsExcept(p, nil)
}

// ReadIDsExcept implements gfx.FilteredIDReader. Preserve the packed
// instance indices even when a helper and an object share a draw batch.
func (r *Renderer) ReadIDsExcept(p *gfx.FramePacket, exclude map[uuid.UUID]bool) (*gfx.IDBuffer, error) {
	if r.closed {
		return nil, gfx.ErrClosed
	}
	if p == nil || r.ctx.Packet != p || len(p.Views) != 1 || !r.builtins || r.inFrame || len(p.Instances) > 0xffffff {
		return nil, fmt.Errorf("render: picking requires a rendered single view with at most 16777215 instances")
	}
	t := r.cur
	color, err := r.dev.CreateTexture(&gfx.TextureDesc{Label: "pick.color", Width: t.nativeW, Height: t.nativeH, Format: gfx.FormatRGBA8Unorm, Usage: gfx.TextureRenderTarget | gfx.TextureCopySrc, Tag: gfx.MemRenderTarget})
	if err != nil {
		return nil, err
	}
	defer r.Defer(color.Resource())
	depth, err := r.dev.CreateTexture(&gfx.TextureDesc{Label: "pick.depth", Width: t.nativeW, Height: t.nativeH, Format: gfx.DepthFormatDefault, Usage: gfx.TextureRenderTarget, Tag: gfx.MemRenderTarget})
	if err != nil {
		return nil, err
	}
	defer r.Defer(depth.Resource())
	c := &r.cmds
	c.Reset()
	c.BeginPass(gfx.RenderPassDesc{Color: gfx.ColorAttachment{Target: color, Load: gfx.LoadClear}, Width: t.nativeW, Height: t.nativeH, HasDepth: true, Depth: gfx.DepthAttachment{Target: depth, Load: gfx.LoadClear, Clear: gfx.DepthClearReverseZ}})
	c.SetBindGroup(0, t.frameGroup)
	c.SetBindGroup(1, t.litGroup)
	for _, b := range r.batches {
		m, msh, ok := r.batchObjects(b)
		if !ok || b.shadowOnly {
			continue
		}
		k := r.pickKey(m, msh, b)
		if b.mirrored {
			k = mirrorKey(k)
		}
		pipe, err := r.cache.Get(k)
		if err != nil {
			return nil, err
		}
		c.SetPipeline(pipe)
		c.SetBindGroup(2, m.group)
		if len(exclude) == 0 {
			r.drawCameraRun(b, msh, b.first, b.count)
			continue
		}
		// Split only around excluded instances. Neither the original packet
		// nor the batches used by the color pass may be rearranged here.
		start, end := b.first, b.first+b.count
		for j := b.first; j < end; j++ {
			if exclude[p.Instances[r.order[j]].Entity] {
				if j > start {
					r.drawCameraRun(b, msh, start, j-start)
				}
				start = j + 1
			}
		}
		if end > start {
			r.drawCameraRun(b, msh, start, end-start)
		}
	}
	c.EndPass()
	idx, err := r.dev.Submit(c)
	if err != nil {
		return nil, err
	}
	r.last = idx
	if err := r.dev.Wait(idx); err != nil {
		return nil, err
	}
	ids := &gfx.IDBuffer{Width: int(t.nativeW), Height: int(t.nativeH), Pixels: make([]byte, int(t.nativeW)*int(t.nativeH)*4), Entities: make([]uuid.UUID, len(p.Instances))}
	if err := gfx.ReadPixels(r.dev, color, gfx.FormatRGBA8Unorm, ids.Pixels); err != nil {
		return nil, err
	}
	for i := range p.Instances {
		ids.Entities[i] = p.Instances[i].Entity
	}
	return ids, nil
}
