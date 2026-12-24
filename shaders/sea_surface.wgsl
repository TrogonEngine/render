// Bind group 3 of the ocean material when it is a wind sea.
#include "sea_data.wgsl"
@group(3) @binding(0) var<uniform> sea: Sea;
@group(3) @binding(1) var sea_maps: texture_2d<f32>;
@group(3) @binding(2) var sea_sampler: sampler;
