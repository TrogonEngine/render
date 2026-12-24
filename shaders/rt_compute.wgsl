#include "types.wgsl"

// Bind group 1 of the ray-tracing pass: the view's depth, the scene's
// BVHs, and the per-pixel results.
@group(1) @binding(0) var rt_depth: texture_depth_2d;
@group(1) @binding(1) var<storage, read> blas_nodes: array<BvhNode>;
@group(1) @binding(2) var<storage, read> blas_tris: array<vec4<f32>>;
@group(1) @binding(3) var<storage, read> tlas_nodes: array<BvhNode>;
@group(1) @binding(4) var<storage, read> rt_instances: array<RtInstance>;
@group(1) @binding(5) var<storage, read_write> rt_out: array<u32>;
// The environment's irradiance, to light what reflections hit.
@group(1) @binding(6) var rt_irradiance: texture_cube_array<f32>;
@group(1) @binding(7) var rt_sampler: sampler;
@group(1) @binding(8) var<storage, read> rt_coverage: array<u32>;
// The light list also contains emitters seen exclusively by secondary rays.
@group(1) @binding(9) var<storage, read> rt_lights: array<Light>;
@group(1) @binding(10) var<storage, read> gi_probes: array<vec4<f32>>;
// Before opaque drawing the view still contains the last submitted HDR
// image and ray resolve. The temporal surface supplies its reverse depth.
@group(1) @binding(11) var rt_previous_hdr: texture_2d<f32>;
@group(1) @binding(12) var rt_previous_depth: texture_2d<f32>;
@group(1) @binding(13) var rt_previous_refl: texture_2d<f32>;
// The shadow of painted clouds (cloud_shadow.wgsl).
@group(1) @binding(14) var cloud_shade_map: texture_2d<f32>;

fn cloud_shade_texel(p: vec2<i32>) -> vec2<f32> { return textureLoad(cloud_shade_map, p, 0).ba; }
