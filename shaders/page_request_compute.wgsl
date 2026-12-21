#include "types.wgsl"
@group(1) @binding(0) var<storage,read> occ_hzb:array<f32>;
@group(1) @binding(1) var<uniform> occ_info:HzbInfo;
@group(1) @binding(2) var<storage,read> page_bounds:array<vec4<f32>>;
@group(1) @binding(3) var<storage,read_write> page_requests:array<f32>;
@group(1) @binding(4) var<storage,read> page_models:array<vec4<f32>>;
