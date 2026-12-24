// Bind group 0 of the passes that light volumes.
#include "plume_data.wgsl"
@group(0) @binding(0) var<uniform> plumes: Plumes;
@group(0) @binding(1) var<storage, read> plume_pool: array<u32>;
@group(0) @binding(2) var<storage, read_write> plume_light: array<u32>;
