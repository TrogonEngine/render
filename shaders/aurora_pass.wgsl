#include "types.wgsl"

// Bind group 1 of the passes that draw an aurora.
@group(1) @binding(0) var<uniform> aurora: AuroraSky;
@group(1) @binding(1) var aurora_shape: texture_2d<f32>; // aurora_shape.wgsl
@group(1) @binding(2) var aurora_view: texture_2d<f32>;  // the view's, half its size
@group(1) @binding(3) var aurora_clamp: sampler;
