// Bind group 0 of the pass that moves the water's vertices.
#include "sea_data.wgsl"
@group(0) @binding(0) var<uniform> sea: Sea;
@group(0) @binding(1) var sea_maps: texture_2d<f32>;
@group(0) @binding(2) var sea_sampler: sampler;
@group(0) @binding(3) var<storage, read_write> sea_mesh: array<f32>;
