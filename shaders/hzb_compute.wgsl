#include "types.wgsl"

// Bind group 1 of the depth pyramid build: the view's depth, the pyramid,
// and the level this dispatch writes.
@group(1) @binding(0) var hzb_depth: texture_depth_2d;
@group(1) @binding(1) var<storage, read_write> hzb_levels: array<f32>;
@group(1) @binding(2) var<uniform> hzb_step: HzbStep;
