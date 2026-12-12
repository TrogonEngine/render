#include "types.wgsl"

// Bind group 1 of the cluster-culling pass.
@group(1) @binding(0) var<storage, read> cull_jobs: array<CullJob>;
@group(1) @binding(1) var<storage, read> cull_meshlets: array<CullMeshlet>;
@group(1) @binding(2) var<storage, read> cull_indices: array<u32>;
@group(1) @binding(3) var<storage, read_write> cull_out: array<u32>;
@group(1) @binding(4) var<storage, read_write> cull_args: array<atomic<u32>>;
