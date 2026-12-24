#include "types.wgsl"

// Bind group 1 of the passes that draw rainbows and halos.
@group(1) @binding(0) var<uniform> optics: OpticsSky;
@group(1) @binding(1) var optics_table: texture_2d<f32>; // by angle: rainbow, halo, dogs of the sun, dogs of the moon
@group(1) @binding(2) var optics_map: texture_2d<f32>;   // the painted clouds
@group(1) @binding(3) var optics_shade: texture_2d<f32>; // and their shadow
@group(1) @binding(4) var optics_tile: sampler;
@group(1) @binding(5) var optics_clamp: sampler;
