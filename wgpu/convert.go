package wgpu

import (
	"fmt"

	"github.com/gogpu/gputypes"
	gw "github.com/gogpu/wgpu"

	"github.com/trogonengine/core/contracts/gfx"
)

// wantedFeatures are the optional features requested when the adapter has
// them.
const wantedFeatures = gputypes.Features(gputypes.FeatureTextureCompressionBC) |
	gputypes.Features(gputypes.FeatureFloat32Filterable) |
	gputypes.Features(gputypes.FeatureIndirectFirstInstance) |
	gputypes.Features(gputypes.FeatureMultiDrawIndirect)

func fromFeatures(f gputypes.Features) gfx.Features {
	var out gfx.Features
	if f.Contains(gputypes.FeatureTextureCompressionBC) {
		out |= gfx.FeatureTextureCompressionBC
	}
	if f.Contains(gputypes.FeatureFloat32Filterable) {
		out |= gfx.FeatureFloat32Filterable
	}
	if f.Contains(gputypes.FeatureTimestampQuery) {
		out |= gfx.FeatureTimestampQuery
	}
	if f.Contains(gputypes.FeatureIndirectFirstInstance) {
		out |= gfx.FeatureIndirectFirstInstance
	}
	if f.Contains(gputypes.FeatureMultiDrawIndirect) {
		out |= gfx.FeatureMultiDrawIndirect
	}
	if f.Contains(gputypes.FeatureDepth32FloatStencil8) {
		out |= gfx.FeatureDepth32FloatStencil8
	}
	return out
}

func fromLimits(l gputypes.Limits) gfx.Limits {
	return gfx.Limits{
		MaxTextureDimension1D:                     uint64(l.MaxTextureDimension1D),
		MaxTextureDimension2D:                     uint64(l.MaxTextureDimension2D),
		MaxTextureDimension3D:                     uint64(l.MaxTextureDimension3D),
		MaxTextureArrayLayers:                     uint64(l.MaxTextureArrayLayers),
		MaxBindGroups:                             uint64(l.MaxBindGroups),
		MaxBindGroupsPlusVertexBuffers:            uint64(l.MaxBindGroupsPlusVertexBuffers),
		MaxBindingsPerBindGroup:                   uint64(l.MaxBindingsPerBindGroup),
		MaxDynamicUniformBuffersPerPipelineLayout: uint64(l.MaxDynamicUniformBuffersPerPipelineLayout),
		MaxDynamicStorageBuffersPerPipelineLayout: uint64(l.MaxDynamicStorageBuffersPerPipelineLayout),
		MaxSampledTexturesPerShaderStage:          uint64(l.MaxSampledTexturesPerShaderStage),
		MaxSamplersPerShaderStage:                 uint64(l.MaxSamplersPerShaderStage),
		MaxStorageBuffersPerShaderStage:           uint64(l.MaxStorageBuffersPerShaderStage),
		MaxStorageTexturesPerShaderStage:          uint64(l.MaxStorageTexturesPerShaderStage),
		MaxUniformBuffersPerShaderStage:           uint64(l.MaxUniformBuffersPerShaderStage),
		MaxUniformBufferBindingSize:               l.MaxUniformBufferBindingSize,
		MaxStorageBufferBindingSize:               l.MaxStorageBufferBindingSize,
		MinUniformBufferOffsetAlignment:           uint64(l.MinUniformBufferOffsetAlignment),
		MinStorageBufferOffsetAlignment:           uint64(l.MinStorageBufferOffsetAlignment),
		MaxVertexBuffers:                          uint64(l.MaxVertexBuffers),
		MaxBufferSize:                             l.MaxBufferSize,
		MaxVertexAttributes:                       uint64(l.MaxVertexAttributes),
		MaxVertexBufferArrayStride:                uint64(l.MaxVertexBufferArrayStride),
		MaxInterStageShaderVariables:              uint64(l.MaxInterStageShaderVariables),
		MaxColorAttachments:                       uint64(l.MaxColorAttachments),
		MaxColorAttachmentBytesPerSample:          uint64(l.MaxColorAttachmentBytesPerSample),
		MaxComputeWorkgroupStorageSize:            uint64(l.MaxComputeWorkgroupStorageSize),
		MaxComputeInvocationsPerWorkgroup:         uint64(l.MaxComputeInvocationsPerWorkgroup),
		MaxComputeWorkgroupSizeX:                  uint64(l.MaxComputeWorkgroupSizeX),
		MaxComputeWorkgroupSizeY:                  uint64(l.MaxComputeWorkgroupSizeY),
		MaxComputeWorkgroupSizeZ:                  uint64(l.MaxComputeWorkgroupSizeZ),
		MaxComputeWorkgroupsPerDimension:          uint64(l.MaxComputeWorkgroupsPerDimension),
		MaxNonSamplerBindings:                     uint64(l.MaxNonSamplerBindings),
	}
}

// u32 narrows a limit; clamped limits never exceed what the adapter
// reported in a uint32.
func u32(v uint64) uint32 { return uint32(min(v, 1<<32-1)) }

func toLimits(l gfx.Limits) gputypes.Limits {
	return gputypes.Limits{
		MaxTextureDimension1D:                     u32(l.MaxTextureDimension1D),
		MaxTextureDimension2D:                     u32(l.MaxTextureDimension2D),
		MaxTextureDimension3D:                     u32(l.MaxTextureDimension3D),
		MaxTextureArrayLayers:                     u32(l.MaxTextureArrayLayers),
		MaxBindGroups:                             u32(l.MaxBindGroups),
		MaxBindGroupsPlusVertexBuffers:            u32(l.MaxBindGroupsPlusVertexBuffers),
		MaxBindingsPerBindGroup:                   u32(l.MaxBindingsPerBindGroup),
		MaxDynamicUniformBuffersPerPipelineLayout: u32(l.MaxDynamicUniformBuffersPerPipelineLayout),
		MaxDynamicStorageBuffersPerPipelineLayout: u32(l.MaxDynamicStorageBuffersPerPipelineLayout),
		MaxSampledTexturesPerShaderStage:          u32(l.MaxSampledTexturesPerShaderStage),
		MaxSamplersPerShaderStage:                 u32(l.MaxSamplersPerShaderStage),
		MaxStorageBuffersPerShaderStage:           u32(l.MaxStorageBuffersPerShaderStage),
		MaxStorageTexturesPerShaderStage:          u32(l.MaxStorageTexturesPerShaderStage),
		MaxUniformBuffersPerShaderStage:           u32(l.MaxUniformBuffersPerShaderStage),
		MaxUniformBufferBindingSize:               l.MaxUniformBufferBindingSize,
		MaxStorageBufferBindingSize:               l.MaxStorageBufferBindingSize,
		MinUniformBufferOffsetAlignment:           u32(l.MinUniformBufferOffsetAlignment),
		MinStorageBufferOffsetAlignment:           u32(l.MinStorageBufferOffsetAlignment),
		MaxVertexBuffers:                          u32(l.MaxVertexBuffers),
		MaxBufferSize:                             l.MaxBufferSize,
		MaxVertexAttributes:                       u32(l.MaxVertexAttributes),
		MaxVertexBufferArrayStride:                u32(l.MaxVertexBufferArrayStride),
		MaxInterStageShaderVariables:              u32(l.MaxInterStageShaderVariables),
		MaxColorAttachments:                       u32(l.MaxColorAttachments),
		MaxColorAttachmentBytesPerSample:          u32(l.MaxColorAttachmentBytesPerSample),
		MaxComputeWorkgroupStorageSize:            u32(l.MaxComputeWorkgroupStorageSize),
		MaxComputeInvocationsPerWorkgroup:         u32(l.MaxComputeInvocationsPerWorkgroup),
		MaxComputeWorkgroupSizeX:                  u32(l.MaxComputeWorkgroupSizeX),
		MaxComputeWorkgroupSizeY:                  u32(l.MaxComputeWorkgroupSizeY),
		MaxComputeWorkgroupSizeZ:                  u32(l.MaxComputeWorkgroupSizeZ),
		MaxComputeWorkgroupsPerDimension:          u32(l.MaxComputeWorkgroupsPerDimension),
		MaxNonSamplerBindings:                     u32(l.MaxNonSamplerBindings),
	}
}

func deviceType(t gputypes.DeviceType) gfx.DeviceType {
	switch t {
	case gputypes.DeviceTypeIntegratedGPU:
		return gfx.DeviceIntegratedGPU
	case gputypes.DeviceTypeDiscreteGPU:
		return gfx.DeviceDiscreteGPU
	case gputypes.DeviceTypeVirtualGPU:
		return gfx.DeviceVirtualGPU
	case gputypes.DeviceTypeCPU:
		return gfx.DeviceCPU
	}
	return gfx.DeviceOther
}

// formatPairs maps the engine's texture formats to the library's.
func formatPairs() [gfx.NumTextureFormats]gputypes.TextureFormat {
	var t [gfx.NumTextureFormats]gputypes.TextureFormat
	t[gfx.FormatRGBA8Unorm] = gputypes.TextureFormatRGBA8Unorm
	t[gfx.FormatRGBA8UnormSRGB] = gputypes.TextureFormatRGBA8UnormSrgb
	t[gfx.FormatBGRA8Unorm] = gputypes.TextureFormatBGRA8Unorm
	t[gfx.FormatBGRA8UnormSRGB] = gputypes.TextureFormatBGRA8UnormSrgb
	t[gfx.FormatRGBA16Float] = gputypes.TextureFormatRGBA16Float
	t[gfx.FormatDepth32Float] = gputypes.TextureFormatDepth32Float
	t[gfx.FormatDepth24Plus] = gputypes.TextureFormatDepth24Plus
	t[gfx.FormatR8Unorm] = gputypes.TextureFormatR8Unorm
	t[gfx.FormatBC1RGBAUnorm] = gputypes.TextureFormatBC1RGBAUnorm
	t[gfx.FormatBC1RGBAUnormSRGB] = gputypes.TextureFormatBC1RGBAUnormSrgb
	t[gfx.FormatBC3RGBAUnorm] = gputypes.TextureFormatBC3RGBAUnorm
	t[gfx.FormatBC3RGBAUnormSRGB] = gputypes.TextureFormatBC3RGBAUnormSrgb
	t[gfx.FormatBC4RUnorm] = gputypes.TextureFormatBC4RUnorm
	t[gfx.FormatBC5RGUnorm] = gputypes.TextureFormatBC5RGUnorm
	t[gfx.FormatBC7RGBAUnorm] = gputypes.TextureFormatBC7RGBAUnorm
	t[gfx.FormatBC7RGBAUnormSRGB] = gputypes.TextureFormatBC7RGBAUnormSrgb
	return t
}

func textureFormat(f gfx.TextureFormat) (gputypes.TextureFormat, error) {
	if f < gfx.NumTextureFormats {
		if w := formatPairs()[f]; w != 0 {
			return w, nil
		}
	}
	return 0, fmt.Errorf("%w: texture format %d", gfx.ErrUnsupported, f)
}

// fromTextureFormat maps a library format to the engine's.
func fromTextureFormat(f gputypes.TextureFormat) (gfx.TextureFormat, error) {
	for g, w := range formatPairs() {
		if w == f && w != 0 {
			return gfx.TextureFormat(g), nil
		}
	}
	return 0, fmt.Errorf("%w: library texture format %v", gfx.ErrUnsupported, f)
}

// viewDimension is how a texture of dimension d is bound for sampling.
func viewDimension(d gfx.TextureDimension) gputypes.TextureViewDimension {
	switch d {
	case gfx.TextureDim2DArray:
		return gputypes.TextureViewDimension2DArray
	case gfx.TextureDimCube:
		return gputypes.TextureViewDimensionCube
	case gfx.TextureDimCubeArray:
		return gputypes.TextureViewDimensionCubeArray
	}
	return gputypes.TextureViewDimension2D
}

func sampleType(t gfx.SampleType) gputypes.TextureSampleType {
	switch t {
	case gfx.SampleUnfilterableFloat:
		return gputypes.TextureSampleTypeUnfilterableFloat
	case gfx.SampleDepth:
		return gputypes.TextureSampleTypeDepth
	}
	return gputypes.TextureSampleTypeFloat
}

func filterMode(f gfx.FilterMode) gputypes.FilterMode {
	if f == gfx.FilterNearest {
		return gputypes.FilterModeNearest
	}
	return gputypes.FilterModeLinear
}

func addressMode(a gfx.AddressMode) gputypes.AddressMode {
	switch a {
	case gfx.AddressRepeat:
		return gputypes.AddressModeRepeat
	case gfx.AddressMirror:
		return gputypes.AddressModeMirrorRepeat
	}
	return gputypes.AddressModeClampToEdge
}

// layoutEntry converts one bind-group layout entry.
func layoutEntry(e gfx.BindingLayout) (gputypes.BindGroupLayoutEntry, error) {
	out := gputypes.BindGroupLayoutEntry{Binding: e.Binding, Visibility: bindingVisibility(e)}
	switch e.Type {
	case gfx.BindingTexture:
		out.Texture = &gputypes.TextureBindingLayout{SampleType: sampleType(e.Sample), ViewDimension: viewDimension(e.View)}
	case gfx.BindingSampler:
		out.Sampler = &gputypes.SamplerBindingLayout{Type: gputypes.SamplerBindingTypeFiltering}
	case gfx.BindingComparisonSampler:
		out.Sampler = &gputypes.SamplerBindingLayout{Type: gputypes.SamplerBindingTypeComparison}
	default:
		t, err := bindingType(e.Type)
		if err != nil {
			return out, err
		}
		out.Buffer = &gputypes.BufferBindingLayout{Type: t, HasDynamicOffset: e.HasDynamicOffset, MinBindingSize: e.MinBindingSize}
	}
	return out, nil
}

func bufferUsage(u gfx.BufferUsage) gputypes.BufferUsage {
	var out gputypes.BufferUsage
	for _, m := range [...]struct {
		g gfx.BufferUsage
		w gputypes.BufferUsage
	}{
		{gfx.BufferVertex, gputypes.BufferUsageVertex},
		{gfx.BufferIndex, gputypes.BufferUsageIndex},
		{gfx.BufferUniform, gputypes.BufferUsageUniform},
		{gfx.BufferStorage, gputypes.BufferUsageStorage},
		{gfx.BufferCopySrc, gputypes.BufferUsageCopySrc},
		{gfx.BufferCopyDst, gputypes.BufferUsageCopyDst},
		{gfx.BufferIndirect, gputypes.BufferUsageIndirect},
	} {
		if u&m.g != 0 {
			out |= m.w
		}
	}
	return out
}

func textureUsage(u gfx.TextureUsage) gputypes.TextureUsage {
	var out gputypes.TextureUsage
	if u&gfx.TextureRenderTarget != 0 {
		out |= gputypes.TextureUsageRenderAttachment
	}
	if u&gfx.TextureCopySrc != 0 {
		out |= gputypes.TextureUsageCopySrc
	}
	if u&gfx.TextureCopyDst != 0 {
		out |= gputypes.TextureUsageCopyDst
	}
	if u&gfx.TextureSampled != 0 {
		out |= gputypes.TextureUsageTextureBinding
	}
	return out
}

func bindingType(t gfx.BindingType) (gputypes.BufferBindingType, error) {
	switch t {
	case gfx.BindingUniformBuffer:
		return gputypes.BufferBindingTypeUniform, nil
	case gfx.BindingStorageBuffer:
		return gputypes.BufferBindingTypeStorage, nil
	case gfx.BindingReadOnlyStorageBuffer:
		return gputypes.BufferBindingTypeReadOnlyStorage, nil
	}
	return 0, fmt.Errorf("%w: binding type %d", gfx.ErrUnsupported, t)
}

// bindingVisibility converts a binding's stages. A storage buffer visible
// to the fragment stage is made visible to the vertex stage too: on Metal a
// fragment-only storage binding fails pipeline creation (S0).
func bindingVisibility(b gfx.BindingLayout) gputypes.ShaderStage {
	v := b.Visibility
	storage := b.Type == gfx.BindingStorageBuffer || b.Type == gfx.BindingReadOnlyStorageBuffer
	if storage && v&gfx.StageFragment != 0 {
		v |= gfx.StageVertex
	}
	var out gputypes.ShaderStage
	if v&gfx.StageVertex != 0 {
		out |= gputypes.ShaderStageVertex
	}
	if v&gfx.StageFragment != 0 {
		out |= gputypes.ShaderStageFragment
	}
	if v&gfx.StageCompute != 0 {
		out |= gputypes.ShaderStageCompute
	}
	return out
}

func vertexFormat(f gfx.VertexFormat) (gputypes.VertexFormat, error) {
	switch f {
	case gfx.VertexFloat32:
		return gputypes.VertexFormatFloat32, nil
	case gfx.VertexFloat32x2:
		return gputypes.VertexFormatFloat32x2, nil
	case gfx.VertexFloat32x3:
		return gputypes.VertexFormatFloat32x3, nil
	case gfx.VertexFloat32x4:
		return gputypes.VertexFormatFloat32x4, nil
	case gfx.VertexUint32:
		return gputypes.VertexFormatUint32, nil
	}
	return 0, fmt.Errorf("%w: vertex format %d", gfx.ErrUnsupported, f)
}

func topology(t gfx.Topology) gputypes.PrimitiveTopology {
	switch t {
	case gfx.TriangleStrip:
		return gputypes.PrimitiveTopologyTriangleStrip
	case gfx.LineList:
		return gputypes.PrimitiveTopologyLineList
	case gfx.LineStrip:
		return gputypes.PrimitiveTopologyLineStrip
	case gfx.PointList:
		return gputypes.PrimitiveTopologyPointList
	}
	return gputypes.PrimitiveTopologyTriangleList
}

func cullMode(c gfx.CullMode) gputypes.CullMode {
	switch c {
	case gfx.CullBack:
		return gputypes.CullModeBack
	case gfx.CullFront:
		return gputypes.CullModeFront
	}
	return gputypes.CullModeNone
}

func compareFunction(c gfx.CompareFunction) gputypes.CompareFunction {
	// The two enums have the same order and values.
	return gputypes.CompareFunction(c)
}

func blendState(b gfx.BlendMode) *gputypes.BlendState {
	var s gputypes.BlendState
	switch b {
	case gfx.BlendAlpha:
		s = gputypes.BlendStateAlpha()
	case gfx.BlendPremultiplied:
		s = gputypes.BlendStatePremultiplied()
	case gfx.BlendAdditive:
		one := gputypes.BlendComponent{SrcFactor: gputypes.BlendFactorOne, DstFactor: gputypes.BlendFactorOne,
			Operation: gputypes.BlendOperationAdd}
		s = gputypes.BlendState{Color: one, Alpha: one}
	default:
		return nil
	}
	return &s
}

func pipelineDescriptor(desc *gfx.PipelineDesc, mod *gw.ShaderModule) (*gw.RenderPipelineDescriptor, error) {
	vbs := make([]gputypes.VertexBufferLayout, len(desc.VertexBuffers))
	for i, vb := range desc.VertexBuffers {
		attrs := make([]gputypes.VertexAttribute, len(vb.Attributes))
		for j, a := range vb.Attributes {
			f, err := vertexFormat(a.Format)
			if err != nil {
				return nil, err
			}
			attrs[j] = gputypes.VertexAttribute{Format: f, Offset: uint64(a.Offset), ShaderLocation: a.Location}
		}
		step := gputypes.VertexStepModeVertex
		if vb.Instance {
			step = gputypes.VertexStepModeInstance
		}
		vbs[i] = gputypes.VertexBufferLayout{ArrayStride: uint64(vb.Stride), StepMode: step, Attributes: attrs}
	}
	rd := &gw.RenderPipelineDescriptor{
		Label:  desc.Label,
		Vertex: gw.VertexState{Module: mod, EntryPoint: desc.VertexEntry, Buffers: vbs},
		Primitive: gputypes.PrimitiveState{
			Topology:  topology(desc.Topology),
			FrontFace: gputypes.FrontFaceCCW,
			CullMode:  cullMode(desc.Cull),
		},
		Multisample: gputypes.MultisampleState{Count: max(desc.SampleCount, 1), Mask: 0xFFFFFFFF},
	}
	// A depth-only pipeline (shadow maps, depth prepass) has no fragment
	// stage unless it names one (alpha-tested casters discard).
	if desc.FragmentEntry != "" {
		rd.Fragment = &gw.FragmentState{Module: mod, EntryPoint: desc.FragmentEntry}
		if desc.ColorFormat != gfx.FormatUndefined {
			color, err := textureFormat(desc.ColorFormat)
			if err != nil {
				return nil, err
			}
			rd.Fragment.Targets = []gputypes.ColorTargetState{{Format: color, Blend: blendState(desc.Blend),
				WriteMask: gputypes.ColorWriteMaskAll}}
		}
	}
	if desc.Depth.Format != gfx.FormatUndefined {
		df, err := textureFormat(desc.Depth.Format)
		if err != nil {
			return nil, err
		}
		rd.DepthStencil = &gw.DepthStencilState{
			Format:            df,
			DepthWriteEnabled: desc.Depth.Write,
			DepthCompare:      compareFunction(desc.Depth.Compare),
		}
	}
	return rd, nil
}
