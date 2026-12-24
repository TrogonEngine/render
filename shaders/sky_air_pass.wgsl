#include "types.wgsl"

// Bind group 1 of the passes of the physically based sky.
@group(1) @binding(0) var<uniform> air: SkyAir;
@group(1) @binding(1) var air_through: texture_2d<f32>; // light left after crossing the air
@group(1) @binding(2) var air_spread: texture_2d<f32>;  // light scattered more than once
@group(1) @binding(3) var air_view: texture_2d<f32>;    // the sky around the camera
@group(1) @binding(4) var air_far: texture_2d<f32>;     // the air in front of things
@group(1) @binding(5) var air_sampler: sampler;
