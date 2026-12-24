#include "types.wgsl"

// Bind group 1 of the passes that draw painted clouds.
@group(1) @binding(0) var<uniform> clouds: CloudSky;
@group(1) @binding(1) var cloud_map: texture_2d<f32>;
@group(1) @binding(2) var cloud_noise: texture_2d_array<f32>;
@group(1) @binding(3) var cloud_tile: sampler;
@group(1) @binding(4) var cloud_clamp: sampler;
@group(1) @binding(5) var cloud_last: texture_2d<f32>; // the clouds of the last frame, the finished ones, or the BRDF
@group(1) @binding(6) var cloud_other: texture_2d<f32>; // the table of the air, or the clouds just marched
