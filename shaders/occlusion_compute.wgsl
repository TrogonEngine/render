#include "types.wgsl"

// Bind group 2 of the cluster-culling pass: the view's depth pyramid and
// which meshlets it drew last frame.
@group(2) @binding(0) var<storage, read> occ_hzb: array<f32>;
@group(2) @binding(1) var<uniform> occ_info: HzbInfo;
@group(2) @binding(2) var<storage, read_write> occ_visible: array<u32>;
