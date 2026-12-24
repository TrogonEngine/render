package wgpu

import (
	"context"
	"fmt"
	"time"

	"github.com/gogpu/gputypes"
	gw "github.com/trogonengine/gpu"

	"github.com/trogonengine/core"
	"github.com/trogonengine/core/contracts/gfx"
)

// stateCache remembers what is bound in the current render pass, so
// commands that would rebind the same object are dropped (decision 0024).
type stateCache struct {
	pipeline uint64
	groups   [4]uint64
	vbufs    [8]struct{ id, offset uint64 }
	ibuf     struct {
		id, offset uint64
		format     gfx.IndexFormat
	}
	rate uint32
}

func (s *stateCache) reset() { *s = stateCache{} }

// Submit implements [gfx.Device]. It translates l into one command buffer
// and submits it. Handles are resolved under the device lock, which is held
// for the whole translation.
func (d *Device) Submit(l *gfx.CommandList) (gfx.SubmissionIndex, error) {
	return d.submit(l, nil)
}

// The native profiler supplies these hooks only for explicit captures.
type passQueries interface {
	compute() *gw.ComputePassDescriptor
	beginRender(*gw.RenderPassDescriptor)
	endRender(*gw.RenderPassDescriptor)
	resolve(*gw.CommandEncoder)
}

func (d *Device) submit(l *gfx.CommandList, queries passQueries) (gfx.SubmissionIndex, error) {
	d.freeCommandBuffers()
	d.mu.Lock()
	defer d.mu.Unlock()
	if d.closed {
		return 0, gfx.ErrClosed
	}
	enc, err := d.dev.CreateCommandEncoder(nil)
	if err != nil {
		return 0, fmt.Errorf("wgpu: command encoder: %w", err)
	}
	var surface bool
	var pass *gw.RenderPassEncoder
	var cpass *gw.ComputePassEncoder
	fail := func(i int, err error) (gfx.SubmissionIndex, error) {
		if pass != nil {
			_ = pass.End()
		}
		if cpass != nil {
			_ = cpass.End()
		}
		enc.DiscardEncoding()
		return 0, fmt.Errorf("wgpu: command %d (%s): %w", i, l.Cmds[i].Op, err)
	}
	calls, skipped, draws := uint64(0), uint64(0), uint64(0)
	st := &d.state
	for i := range l.Cmds {
		c := &l.Cmds[i]
		if c.Op == gfx.OpNativeCompute {
			if pass != nil || cpass != nil || uint64(c.Index) >= uint64(len(l.NativePasses)) {
				return fail(i, fmt.Errorf("invalid native pass"))
			}
			job := l.NativePasses[c.Index]
			if (job.Backend != gfx.BackendVulkan && job.Backend != gfx.BackendMetal) || d.caps.Backend != job.Backend || job.Record == nil {
				return fail(i, gfx.ErrUnsupported)
			}
			images := make([]*gw.Texture, len(job.Storage))
			for j, id := range job.Storage {
				tex, ok := d.textures.Get(core.Handle[textureObj](id))
				if !ok || tex.t == nil || tex.borrowed {
					return fail(i, d.invalid(id.Resource()))
				}
				images[j] = tex.t
			}
			encode := enc.VulkanStoragePass
			if job.Backend == gfx.BackendMetal {
				encode = enc.MetalStoragePass
			}
			if err := encode(images, job.Record); err != nil {
				return fail(i, err)
			}
			calls++
			continue
		}
		begin := c.Op == gfx.OpBeginPass || c.Op == gfx.OpBeginCompute
		if !begin && pass == nil && cpass == nil {
			if c.Op == gfx.OpEndPass {
				return fail(i, fmt.Errorf("EndPass outside a pass"))
			}
			return fail(i, fmt.Errorf("command outside a pass"))
		}
		if begin && (pass != nil || cpass != nil) {
			return fail(i, fmt.Errorf("%s inside a pass", c.Op))
		}
		if cpass != nil {
			// A compute pass: pipelines, bind groups and dispatches.
			switch c.Op {
			case gfx.OpEndPass:
				err := cpass.End()
				cpass = nil
				calls++
				if err != nil {
					return fail(i, err)
				}
			case gfx.OpSetPipeline:
				p, ok := d.pipelines.Get(core.Handle[pipelineObj](c.ID))
				if !ok {
					return fail(i, d.invalid(gfx.PipelineID(c.ID).Resource()))
				}
				if p.cp == nil {
					return fail(i, fmt.Errorf("render pipeline in a compute pass"))
				}
				cpass.SetPipeline(p.cp)
				calls++
			case gfx.OpSetBindGroup:
				g, ok := d.bindGroups.Get(core.Handle[bindGroupObj](c.ID))
				if !ok {
					return fail(i, d.invalid(gfx.BindGroupID(c.ID).Resource()))
				}
				cpass.SetBindGroup(c.Slot, g.g, nil)
				calls++
			case gfx.OpDispatch:
				if n := uint64(max(c.Count, c.Instances, c.First)); n > d.caps.Limits.MaxComputeWorkgroupsPerDimension {
					return fail(i, over("dispatch", "MaxComputeWorkgroupsPerDimension", n, d.caps.Limits.MaxComputeWorkgroupsPerDimension))
				}
				cpass.Dispatch(c.Count, c.Instances, c.First)
				calls++
			case gfx.OpDispatchIndirect:
				b, ok := d.buffers.Get(core.Handle[bufferObj](c.ID))
				if !ok {
					return fail(i, d.invalid(gfx.BufferID(c.ID).Resource()))
				}
				cpass.DispatchIndirect(b.b, c.Offset)
				calls++
			default:
				return fail(i, fmt.Errorf("%s in a compute pass", c.Op))
			}
			continue
		}
		switch c.Op {
		case gfx.OpBeginCompute:
			var desc *gw.ComputePassDescriptor
			if queries != nil {
				desc = queries.compute()
			}
			if cpass, err = enc.BeginComputePass(desc); err != nil {
				cpass = nil
				return fail(i, err)
			}
			calls++
		case gfx.OpBeginPass:
			if int(c.Index) >= len(l.Passes) {
				return fail(i, fmt.Errorf("pass index %d out of range", c.Index))
			}
			surface = surface || d.usesSurface(l.Passes[c.Index].Color)
			if err := d.fillPassDesc(&l.Passes[c.Index]); err != nil {
				return fail(i, err)
			}
			if queries != nil {
				queries.beginRender(&d.passDesc)
			}
			pass, err = enc.BeginRenderPass(&d.passDesc)
			if queries != nil {
				queries.endRender(&d.passDesc)
			}
			if err != nil {
				pass = nil
				return fail(i, err)
			}
			st.reset()
			calls++
			if p := &l.Passes[c.Index]; p.Width != 0 || p.Height != 0 {
				// The top-left part of the attachments (a view in a
				// bucket-sized target).
				pass.SetViewport(gputypes.Viewport{Width: float32(p.Width), Height: float32(p.Height), MaxDepth: 1})
				pass.SetScissorRect(gputypes.ScissorRect{Width: p.Width, Height: p.Height})
				calls += 2
			}
		case gfx.OpEndPass:
			err := pass.End()
			pass = nil
			calls++
			if err != nil {
				return fail(i, err)
			}
		case gfx.OpSetPipeline:
			if st.pipeline == c.ID {
				skipped++
				continue
			}
			p, ok := d.pipelines.Get(core.Handle[pipelineObj](c.ID))
			if !ok {
				return fail(i, d.invalid(gfx.PipelineID(c.ID).Resource()))
			}
			if p.p == nil {
				return fail(i, fmt.Errorf("compute pipeline in a render pass"))
			}
			pass.SetPipeline(p.p)
			st.pipeline = c.ID
			calls++
		case gfx.OpSetBindGroup:
			if c.Slot < uint32(len(st.groups)) && st.groups[c.Slot] == c.ID {
				skipped++
				continue
			}
			g, ok := d.bindGroups.Get(core.Handle[bindGroupObj](c.ID))
			if !ok {
				return fail(i, d.invalid(gfx.BindGroupID(c.ID).Resource()))
			}
			pass.SetBindGroup(c.Slot, g.g, nil)
			if c.Slot < uint32(len(st.groups)) {
				st.groups[c.Slot] = c.ID
			}
			calls++
		case gfx.OpSetVertexBuffer:
			if c.Slot < uint32(len(st.vbufs)) && st.vbufs[c.Slot].id == c.ID && st.vbufs[c.Slot].offset == c.Offset {
				skipped++
				continue
			}
			b, ok := d.buffers.Get(core.Handle[bufferObj](c.ID))
			if !ok {
				return fail(i, d.invalid(gfx.BufferID(c.ID).Resource()))
			}
			pass.SetVertexBuffer(c.Slot, b.b, c.Offset)
			if c.Slot < uint32(len(st.vbufs)) {
				st.vbufs[c.Slot].id, st.vbufs[c.Slot].offset = c.ID, c.Offset
			}
			calls++
		case gfx.OpSetIndexBuffer:
			if st.ibuf.id == c.ID && st.ibuf.offset == c.Offset && st.ibuf.format == c.Format {
				skipped++
				continue
			}
			b, ok := d.buffers.Get(core.Handle[bufferObj](c.ID))
			if !ok {
				return fail(i, d.invalid(gfx.BufferID(c.ID).Resource()))
			}
			f := gputypes.IndexFormatUint32
			if c.Format == gfx.IndexUint16 {
				f = gputypes.IndexFormatUint16
			}
			pass.SetIndexBuffer(b.b, f, c.Offset)
			st.ibuf.id, st.ibuf.offset, st.ibuf.format = c.ID, c.Offset, c.Format
			calls++
		case gfx.OpDraw:
			pass.Draw(gputypes.DrawArgs{VertexCount: c.Count, InstanceCount: c.Instances,
				FirstVertex: c.First, FirstInstance: c.FirstInstance})
			calls++
			draws++
		case gfx.OpDrawIndexed:
			pass.DrawIndexed(gputypes.DrawIndexedArgs{IndexCount: c.Count, InstanceCount: c.Instances,
				FirstIndex: c.First, BaseVertex: c.BaseVertex, FirstInstance: c.FirstInstance})
			calls++
			draws++
		case gfx.OpDrawIndirect, gfx.OpDrawIndexedIndirect:
			b, ok := d.buffers.Get(core.Handle[bufferObj](c.ID))
			if !ok {
				return fail(i, d.invalid(gfx.BufferID(c.ID).Resource()))
			}
			switch {
			case c.Op == gfx.OpDrawIndirect:
				pass.DrawIndirect(b.b, c.Offset)
			case c.Count > 1:
				pass.MultiDrawIndexedIndirect(b.b, c.Offset, c.Count)
			default:
				pass.DrawIndexedIndirect(b.b, c.Offset)
			}
			calls++
			draws++
		case gfx.OpSetShadingRate:
			if st.rate == c.Index {
				skipped++
				continue
			}
			if rate := gfx.ShadingRate(c.Index); c.Index > 255 || !rate.Valid() || !d.caps.Features.Has(gfx.FeatureVariableRateShading) {
				return fail(i, fmt.Errorf("%w: shading rate %d", gfx.ErrUnsupported, c.Index))
			}
			pass.SetShadingRate(gw.ShadingRate(c.Index))
			st.rate = c.Index
			calls++
		case gfx.OpDispatch, gfx.OpDispatchIndirect:
			return fail(i, fmt.Errorf("%s in a render pass", c.Op))
		default:
			return fail(i, fmt.Errorf("unknown op %d", c.Op))
		}
	}
	if cpass != nil {
		_ = cpass.End()
		enc.DiscardEncoding()
		return 0, fmt.Errorf("wgpu: command list ends inside a compute pass")
	}
	if pass != nil {
		_ = pass.End()
		enc.DiscardEncoding()
		return 0, fmt.Errorf("wgpu: command list ends inside a pass")
	}
	if queries != nil {
		queries.resolve(enc)
	}
	cb, err := enc.Finish()
	if err != nil {
		return 0, fmt.Errorf("wgpu: finish: %w", err)
	}
	idx, err := d.submitBuffer(cb, surface)
	if err != nil {
		d.dev.FreeCommandBuffer(cb)
		return 0, fmt.Errorf("wgpu: submit: %w", err)
	}
	d.cbs = append(d.cbs, inflightCB{cb, gfx.SubmissionIndex(idx)})
	d.stats.Submits++
	d.stats.Commands += uint64(len(l.Cmds))
	d.stats.DriverCalls += calls
	d.stats.Skipped += skipped
	d.stats.Draws += draws
	return gfx.SubmissionIndex(idx), nil
}

// fillPassDesc writes p into the reused pass descriptor. A pass with no
// colour target is depth-only.
func (d *Device) fillPassDesc(p *gfx.RenderPassDesc) error {
	d.passDesc.Label = p.Label
	d.passDesc.ColorAttachments = d.colorAtt[:0]
	d.passDesc.ShadingRate = nil
	if p.ShadingRate != 0 {
		rates, ok := d.textures.Get(core.Handle[textureObj](p.ShadingRate))
		if !ok {
			return d.invalid(p.ShadingRate.Resource())
		}
		d.passDesc.ShadingRate = rates.view
	}
	if (p.Width == 0) != (p.Height == 0) {
		return fmt.Errorf("wgpu: pass %q has a drawn area of %dx%d", p.Label, p.Width, p.Height)
	}
	// area checks that the drawn area fits an attachment of w by h.
	area := func(t *textureObj, mip uint32) error {
		if w, h := max(t.w>>mip, 1), max(t.h>>mip, 1); p.Width > w || p.Height > h {
			return fmt.Errorf("wgpu: pass %q draws %dx%d into %q of %dx%d", p.Label, p.Width, p.Height, t.label, w, h)
		}
		return nil
	}
	var colorSamples uint32
	if p.Color.Resolve != 0 && p.Color.Target == 0 {
		return fmt.Errorf("wgpu: missing multisample source")
	}
	if p.Color.Target != 0 {
		ct, ok := d.textures.Get(core.Handle[textureObj](p.Color.Target))
		if !ok {
			return d.invalid(p.Color.Target.Resource())
		}
		colorSamples = max(ct.samples, 1)
		if err := area(ct, p.Color.Mip); err != nil {
			return err
		}
		view, err := d.attachment(ct, p.Color.Layer, p.Color.Mip)
		if err != nil {
			return err
		}
		load := gputypes.LoadOpClear
		if p.Color.Load == gfx.LoadKeep {
			load = gputypes.LoadOpLoad
		}
		c := p.Color.Clear
		d.colorAtt[0] = gw.RenderPassColorAttachment{View: view, LoadOp: load, StoreOp: gputypes.StoreOpStore,
			ClearValue: gputypes.Color{R: c.R, G: c.G, B: c.B, A: c.A}}
		if p.Color.Resolve != 0 {
			dst, ok := d.textures.Get(core.Handle[textureObj](p.Color.Resolve))
			if !ok {
				return d.invalid(p.Color.Resolve.Resource())
			}
			if ct.samples < 2 || dst.samples > 1 || ct.format != dst.format || ct.w != dst.w || ct.h != dst.h {
				return fmt.Errorf("wgpu: incompatible resolve from %q to %q", ct.label, dst.label)
			}
			if d.colorAtt[0].ResolveTarget, err = d.attachment(dst, 0, 0); err != nil {
				return err
			}
		}
		d.passDesc.ColorAttachments = d.colorAtt[:1]
	} else if !p.HasDepth {
		return fmt.Errorf("wgpu: pass %q has no colour and no depth target", p.Label)
	}
	d.passDesc.DepthStencilAttachment = nil
	if p.HasDepth {
		dt, ok := d.textures.Get(core.Handle[textureObj](p.Depth.Target))
		if !ok {
			return d.invalid(p.Depth.Target.Resource())
		}
		if colorSamples != 0 && colorSamples != max(dt.samples, 1) {
			return fmt.Errorf("wgpu: pass %q has different colour and depth sample counts", p.Label)
		}
		if err := area(dt, 0); err != nil {
			return err
		}
		view, err := d.attachment(dt, p.Depth.Layer, 0)
		if err != nil {
			return err
		}
		dl := gputypes.LoadOpClear
		if p.Depth.Load == gfx.LoadKeep {
			dl = gputypes.LoadOpLoad
		}
		d.depthAtt = gw.RenderPassDepthStencilAttachment{View: view, DepthLoadOp: dl,
			DepthStoreOp: gputypes.StoreOpStore, DepthClearValue: p.Depth.Clear}
		d.passDesc.DepthStencilAttachment = &d.depthAtt
	}
	return nil
}

// readbackTimeout bounds how long ReadTexture waits for the GPU.
const readbackTimeout = 60 * time.Second

// ReadTexture implements [gfx.Device]. Rows are copied through a staging
// buffer whose rows are padded to 256 bytes, as WebGPU requires.
func (d *Device) ReadTexture(id gfx.TextureID, dst []byte) error {
	return d.ReadTextureRegion(id, 0, 0, dst)
}

// ReadTextureRegion implements [gfx.Device]; a w and h of 0 read the whole
// texture.
func (d *Device) ReadTextureRegion(id gfx.TextureID, w, h uint32, dst []byte) error {
	return d.readMipRegion(id, 0, w, h, dst)
}

// ReadTextureMip reads one complete colour mip with tightly packed rows.
// As with ReadTexture, the texture needs TextureCopySrc.
func (d *Device) ReadTextureMip(id gfx.TextureID, mip uint32, dst []byte) error {
	return d.readMipRegion(id, mip, 0, 0, dst)
}

func (d *Device) readMipRegion(id gfx.TextureID, mip, w, h uint32, dst []byte) error {
	d.mu.Lock()
	o, ok := d.textures.Get(core.Handle[textureObj](id))
	var t textureObj
	if ok {
		t = *o
	}
	closed := d.closed
	d.mu.Unlock()
	switch {
	case closed:
		return gfx.ErrClosed
	case !ok:
		return d.invalid(id.Resource())
	}
	bpp := uint32(t.format.BytesPerPixel())
	if bpp == 0 || t.format.IsDepth() || t.layers > 1 {
		return fmt.Errorf("%w: readback of format %d", gfx.ErrUnsupported, t.format)
	}
	// A zero mip count denotes a single level, including adopted images.
	if levels := max(1, t.mips); mip >= levels {
		return fmt.Errorf("wgpu: read mip %d of %q with %d levels", mip, t.label, levels)
	}
	mw, mh := gfx.MipSize(t.w, t.h, mip)
	if w == 0 && h == 0 {
		w, h = mw, mh
	}
	if w == 0 || h == 0 || w > mw || h > mh {
		return fmt.Errorf("wgpu: read %dx%d of %q, which is %dx%d", w, h, t.label, mw, mh)
	}
	rowBytes := w * bpp
	if len(dst) != int(rowBytes*h) {
		return fmt.Errorf("wgpu: ReadTexture(%q): dst has %d bytes, want %d", t.label, len(dst), rowBytes*h)
	}
	pitch := (rowBytes + 255) &^ 255
	size := uint64(pitch) * uint64(h)
	staging, err := d.dev.CreateBuffer(&gw.BufferDescriptor{Label: "readback", Size: size,
		Usage: gw.BufferUsageCopyDst | gw.BufferUsageMapRead})
	if err != nil {
		return fmt.Errorf("wgpu: readback buffer: %w", err)
	}
	defer staging.Release()

	enc, err := d.dev.CreateCommandEncoder(nil)
	if err != nil {
		return fmt.Errorf("wgpu: command encoder: %w", err)
	}
	enc.CopyTextureToBuffer(t.t, staging, []gw.BufferTextureCopy{{
		BufferLayout: gw.ImageDataLayout{BytesPerRow: pitch, RowsPerImage: h},
		TextureBase:  gw.ImageCopyTexture{Texture: t.t, MipLevel: mip},
		Size:         gw.Extent3D{Width: w, Height: h, DepthOrArrayLayers: 1},
	}})
	cb, err := enc.Finish()
	if err != nil {
		return fmt.Errorf("wgpu: finish: %w", err)
	}
	idx, err := d.submitBuffer(cb, false)
	if err != nil {
		d.dev.FreeCommandBuffer(cb)
		return fmt.Errorf("wgpu: submit: %w", err)
	}
	d.cbs = append(d.cbs, inflightCB{cb, gfx.SubmissionIndex(idx)})
	d.mu.Lock()
	d.stats.Submits++
	d.mu.Unlock()

	ctx, cancel := context.WithTimeout(context.Background(), readbackTimeout)
	defer cancel()
	if err := staging.Map(ctx, gw.MapModeRead, 0, size); err != nil {
		return fmt.Errorf("wgpu: map readback: %w", err)
	}
	rng, err := staging.MappedRange(0, size)
	if err != nil {
		_ = staging.Unmap()
		return fmt.Errorf("wgpu: mapped range: %w", err)
	}
	src := rng.Bytes()
	for y := range h {
		copy(dst[y*rowBytes:(y+1)*rowBytes], src[y*pitch:y*pitch+rowBytes])
	}
	rng.Release() // hands the range back to the library's pool
	if err := staging.Unmap(); err != nil {
		return fmt.Errorf("wgpu: unmap: %w", err)
	}
	d.freeCommandBuffers()
	return nil
}

// ReadBuffer implements [gfx.BufferReader] through a staging buffer.
func (d *Device) ReadBuffer(id gfx.BufferID, offset uint64, dst []byte) error {
	d.mu.Lock()
	o, ok := d.buffers.Get(core.Handle[bufferObj](id))
	var b *gw.Buffer
	var size uint64
	var label string
	if ok {
		b, size, label = o.b, o.size, o.label
	}
	closed := d.closed
	d.mu.Unlock()
	switch {
	case closed:
		return gfx.ErrClosed
	case !ok:
		return d.invalid(id.Resource())
	}
	n := uint64(len(dst))
	if n == 0 {
		return nil
	}
	if offset%4 != 0 || n%4 != 0 || offset+n > size {
		return fmt.Errorf("wgpu: read %d bytes at %d of %q, which has %d", n, offset, label, size)
	}
	// Finish the producer before recording a synchronous Vulkan readback.
	// Mapping the copy alone can return mixed probe generations on Intel
	// after a burst of compute submissions. Async feedback stays in its
	// producer's command buffer and does not use this path.
	if d.caps.Backend == gfx.BackendVulkan && len(d.cbs) > 0 {
		if err := d.Wait(d.cbs[len(d.cbs)-1].idx); err != nil {
			return fmt.Errorf("wgpu: wait before reading %q: %w", label, err)
		}
	}
	staging, err := d.dev.CreateBuffer(&gw.BufferDescriptor{Label: "readback", Size: n,
		Usage: gw.BufferUsageCopyDst | gw.BufferUsageMapRead})
	if err != nil {
		return fmt.Errorf("wgpu: readback buffer: %w", err)
	}
	defer staging.Release()
	enc, err := d.dev.CreateCommandEncoder(nil)
	if err != nil {
		return fmt.Errorf("wgpu: command encoder: %w", err)
	}
	enc.CopyBufferToBuffer(b, offset, staging, 0, n)
	cb, err := enc.Finish()
	if err != nil {
		return fmt.Errorf("wgpu: finish: %w", err)
	}
	idx, err := d.submitBuffer(cb, false)
	if err != nil {
		d.dev.FreeCommandBuffer(cb)
		return fmt.Errorf("wgpu: submit: %w", err)
	}
	d.cbs = append(d.cbs, inflightCB{cb, gfx.SubmissionIndex(idx)})
	d.mu.Lock()
	d.stats.Submits++
	d.mu.Unlock()
	ctx, cancel := context.WithTimeout(context.Background(), readbackTimeout)
	defer cancel()
	if err := staging.Map(ctx, gw.MapModeRead, 0, n); err != nil {
		return fmt.Errorf("wgpu: map readback: %w", err)
	}
	rng, err := staging.MappedRange(0, n)
	if err != nil {
		_ = staging.Unmap()
		return fmt.Errorf("wgpu: mapped range: %w", err)
	}
	copy(dst, rng.Bytes())
	rng.Release()
	if err := staging.Unmap(); err != nil {
		return fmt.Errorf("wgpu: unmap: %w", err)
	}
	d.freeCommandBuffers()
	return nil
}
