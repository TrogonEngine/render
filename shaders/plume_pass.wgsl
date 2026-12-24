// Bind group 2 of the passes that draw volumes and their shadows.
#include "plume_data.wgsl"
@group(2) @binding(0) var<uniform> plumes: Plumes;
@group(2) @binding(1) var<storage, read> plume_pool: array<u32>;
@group(2) @binding(2) var<storage, read> plume_light: array<u32>;
@group(2) @binding(3) var plume_scene: texture_depth_2d;
