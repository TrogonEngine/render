// Package gpupolicy shares GPU requests between the window and headless backends.
package gpupolicy

import "github.com/gogpu/gputypes"

// OptionalFeatures enables timestamp queries, compressed textures, float filtering and batched
// indirect draws where supported. Passes must check the actual device.
const OptionalFeatures = gputypes.Features(gputypes.FeatureTimestampQuery) |
	gputypes.Features(gputypes.FeatureTextureCompressionBC) |
	gputypes.Features(gputypes.FeatureTextureCompressionETC2) |
	gputypes.Features(gputypes.FeatureTextureCompressionASTC) |
	gputypes.Features(gputypes.FeatureFloat32Filterable) |
	gputypes.Features(gputypes.FeatureIndirectFirstInstance) |
	gputypes.Features(gputypes.FeatureMultiDrawIndirect) |
	NativeFeatures

// NativeFeatures are the features of our gpu module that gputypes has no name
// for. This package may import gputypes only, so it repeats the bits;
// TestNativeFeatureBits in render/wgpu compares them with the module's.
const NativeFeatures = BindlessTextures | AsyncCompute | VariableRateShading

// BindlessTextures is gpu.FeatureBindlessTextures.
const BindlessTextures = gputypes.Features(1 << 63)

// AsyncCompute is gpu.FeatureAsyncCompute.
const AsyncCompute = gputypes.Features(1 << 62)

// VariableRateShading is gpu.FeatureVariableRateShading.
const VariableRateShading = gputypes.Features(1 << 61)
