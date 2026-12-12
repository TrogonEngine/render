#include "types.wgsl"

// Bind group 1 of the bloom passes: the level read and its sizes.
@group(1) @binding(0) var<uniform> bloom_step: BloomPass;
@group(1) @binding(1) var bloom_src: texture_2d<f32>;
@group(1) @binding(2) var bloom_sampler: sampler;
