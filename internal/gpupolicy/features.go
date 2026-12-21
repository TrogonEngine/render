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
	gputypes.Features(gputypes.FeatureMultiDrawIndirect)
