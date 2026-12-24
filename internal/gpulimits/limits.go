// Package gpulimits translates device limits and checks the graphics contract.
package gpulimits

import (
	"fmt"

	"github.com/gogpu/gputypes"
	"github.com/trogonengine/core/contracts/gfx"
)

// FromLimits translates native GPU limits for both headless and windowed devices.
func FromLimits(l gputypes.Limits) gfx.Limits {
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

// CheckBaseline verifies the WebGPU core limits required by the built-in
// passes. Extension limits are optional.
func CheckBaseline(adapter string, limits gfx.Limits) error {
	if missing := gfx.BelowBaseline(limits); len(missing) != 0 {
		return fmt.Errorf("%w: %s is below the WebGPU baseline: %v", gfx.ErrUnsupported, adapter, missing)
	}
	return nil
}
