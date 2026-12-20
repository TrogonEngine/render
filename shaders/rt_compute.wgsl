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
