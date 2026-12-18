package wgpu

import (
	"fmt"

	"github.com/gogpu/gputypes"
	gw "github.com/trogonengine/gpu"

	"github.com/trogonengine/core"
	"github.com/trogonengine/core/contracts/gfx"
)

// A limit error identifies the pass or resource, the exact limit a caller
// can look up in Caps, and both numbers. Compare before calling the driver.
func over(label, name string, need, have uint64) error {
	return fmt.Errorf("%w: %q needs %s >= %d, device has %d", gfx.ErrUnsupported, label, name, need, have)
}

func (d *Device) checkTexture(t *gfx.TextureDesc) error {
	l := &d.caps.Limits
	if n := uint64(max(t.Width, t.Height)); n > l.MaxTextureDimension2D {
		return over(t.Label, "MaxTextureDimension2D", n, l.MaxTextureDimension2D)
	}
	if n := uint64(t.LayerCount()); n > l.MaxTextureArrayLayers {
		return over(t.Label, "MaxTextureArrayLayers", n, l.MaxTextureArrayLayers)
	}
	if t.Width == 0 || t.Height == 0 || t.MipCount() > gfx.MipCount(t.Width, t.Height) {
		return fmt.Errorf("%w: %q invalid %dx%d texture with %d mip levels", gfx.ErrUnsupported, t.Label, t.Width, t.Height, t.MipCount())
	}
	return nil
}

// A buffer can be larger than a binding. Check each actual range against
// the binding type declared by the layout, including Size == 0 (the rest).
func (d *Device) checkRange(label string, layout *layoutObj, e gfx.BindGroupEntry, size uint64) error {
	if e.Offset > size || e.Size > size-e.Offset {
		return fmt.Errorf("%w: %q binding %d exceeds buffer of %d bytes", gfx.ErrUnsupported, label, e.Binding, size)
	}
	n := e.Size
	if n == 0 {
		n = size - e.Offset
	}
	l := &d.caps.Limits
	for _, b := range layout.entries {
		if b.Binding != e.Binding {
			continue
		}
		name, limit, align := "MaxStorageBufferBindingSize", l.MaxStorageBufferBindingSize, l.MinStorageBufferOffsetAlignment
		if b.Type == gfx.BindingUniformBuffer {
			name, limit, align = "MaxUniformBufferBindingSize", l.MaxUniformBufferBindingSize, l.MinUniformBufferOffsetAlignment
		}
		if n > limit {
			return over(label, name, n, limit)
		}
		if n == 0 || n < b.MinBindingSize || align != 0 && e.Offset%align != 0 {
			return fmt.Errorf("%w: %q binding %d offset %d size %d requires alignment %d and at least %d bytes", gfx.ErrUnsupported,
				label, e.Binding, e.Offset, n, align, max(1, b.MinBindingSize))
		}
		return nil
	}
	return fmt.Errorf("%w: %q buffer binding %d absent from layout", gfx.ErrUnsupported, label, e.Binding)
}

type stageUsage struct{ uniforms, storage, textures, samplers uint64 }

type layoutUsage struct {
	stages                                       [3]stageUsage
	dynamicUniforms, dynamicStorage, nonSamplers uint64
}

func (u *layoutUsage) add(entries []gfx.BindingLayout) {
	for _, b := range entries {
		if b.Type != gfx.BindingSampler && b.Type != gfx.BindingComparisonSampler {
			u.nonSamplers++
		}
		if b.HasDynamicOffset {
			if b.Type == gfx.BindingUniformBuffer {
				u.dynamicUniforms++
			} else {
				u.dynamicStorage++
			}
		}
		// Use exactly the visibility sent to the backend, including the
		// Metal workaround for fragment-only storage bindings.
		v := bindingVisibility(b)
		for i, stage := range [...]gputypes.ShaderStage{gputypes.ShaderStageVertex, gputypes.ShaderStageFragment, gputypes.ShaderStageCompute} {
			if v&stage == 0 {
				continue
			}
			s := &u.stages[i]
			switch b.Type {
			case gfx.BindingUniformBuffer:
				s.uniforms++
			case gfx.BindingStorageBuffer, gfx.BindingReadOnlyStorageBuffer:
				s.storage++
			case gfx.BindingTexture:
				s.textures++
			case gfx.BindingSampler, gfx.BindingComparisonSampler:
				s.samplers++
			}
		}
	}
}

func (u *layoutUsage) check(label string, l *gfx.Limits) error {
	if u.dynamicUniforms > l.MaxDynamicUniformBuffersPerPipelineLayout {
		return over(label, "MaxDynamicUniformBuffersPerPipelineLayout", u.dynamicUniforms, l.MaxDynamicUniformBuffersPerPipelineLayout)
	}
	if u.dynamicStorage > l.MaxDynamicStorageBuffersPerPipelineLayout {
		return over(label, "MaxDynamicStorageBuffersPerPipelineLayout", u.dynamicStorage, l.MaxDynamicStorageBuffersPerPipelineLayout)
	}
	if l.MaxNonSamplerBindings != 0 && u.nonSamplers > l.MaxNonSamplerBindings {
		return over(label, "MaxNonSamplerBindings", u.nonSamplers, l.MaxNonSamplerBindings)
	}
	for i, stage := range [...]string{"vertex", "fragment", "compute"} {
		s := u.stages[i]
		for _, c := range [...]struct {
			name       string
			need, have uint64
		}{
			{"MaxUniformBuffersPerShaderStage", s.uniforms, l.MaxUniformBuffersPerShaderStage},
			{"MaxStorageBuffersPerShaderStage", s.storage, l.MaxStorageBuffersPerShaderStage},
			{"MaxSampledTexturesPerShaderStage", s.textures, l.MaxSampledTexturesPerShaderStage},
			{"MaxSamplersPerShaderStage", s.samplers, l.MaxSamplersPerShaderStage},
		} {
			if c.need > c.have {
				return over(label+" "+stage, c.name, c.need, c.have)
			}
		}
	}
	return nil
}

// Both compute and graphics pipelines aggregate the groups they actually
// use. Checking just one group at a time misses per-stage overflows.
func (d *Device) pipelineInputs(label string, shader gfx.ShaderID, groups []gfx.BindGroupLayoutID, vertices []gfx.VertexBufferLayout) (*gw.ShaderModule, []*gw.BindGroupLayout, error) {
	l := &d.caps.Limits
	if n := uint64(len(groups)); n > l.MaxBindGroups {
		return nil, nil, over(label, "MaxBindGroups", n, l.MaxBindGroups)
	}
	if n := uint64(len(groups) + len(vertices)); n > l.MaxBindGroupsPlusVertexBuffers {
		return nil, nil, over(label, "MaxBindGroupsPlusVertexBuffers", n, l.MaxBindGroupsPlusVertexBuffers)
	}
	d.mu.Lock()
	defer d.mu.Unlock()
	sh, ok := d.shaders.Get(core.Handle[shaderObj](shader))
	if !ok {
		return nil, nil, fmt.Errorf("wgpu: pipeline %q: %w: shader", label, gfx.ErrInvalidHandle)
	}
	var usage layoutUsage
	layouts := make([]*gw.BindGroupLayout, len(groups))
	for i, id := range groups {
		group, ok := d.layouts.Get(core.Handle[layoutObj](id))
		if !ok {
			return nil, nil, fmt.Errorf("wgpu: pipeline %q: %w: bind-group layout %d", label, gfx.ErrInvalidHandle, i)
		}
		usage.add(group.entries)
		layouts[i] = group.l
	}
	if err := usage.check(label, l); err != nil {
		return nil, nil, err
	}
	return sh.m, layouts, nil
}

func (d *Device) checkGraphics(p *gfx.PipelineDesc) error {
	l := &d.caps.Limits
	if n := uint64(len(p.VertexBuffers)); n > l.MaxVertexBuffers {
		return over(p.Label, "MaxVertexBuffers", n, l.MaxVertexBuffers)
	}
	var count, locations uint64
	for _, v := range p.VertexBuffers {
		if uint64(v.Stride) > l.MaxVertexBufferArrayStride {
			return over(p.Label, "MaxVertexBufferArrayStride", uint64(v.Stride), l.MaxVertexBufferArrayStride)
		}
		count += uint64(len(v.Attributes))
		for _, a := range v.Attributes {
			locations = max(locations, uint64(a.Location)+1)
		}
	}
	if n := max(count, locations); n > l.MaxVertexAttributes {
		return over(p.Label, "MaxVertexAttributes", n, l.MaxVertexAttributes)
	}
	if p.FragmentEntry != "" && p.ColorFormat != gfx.FormatUndefined {
		if l.MaxColorAttachments == 0 {
			return over(p.Label, "MaxColorAttachments", 1, 0)
		}
		if n := uint64(p.ColorFormat.BytesPerPixel()); n > l.MaxColorAttachmentBytesPerSample {
			return over(p.Label, "MaxColorAttachmentBytesPerSample", n, l.MaxColorAttachmentBytesPerSample)
		}
	}
	return nil
}
