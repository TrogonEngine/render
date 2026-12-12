#include "types.wgsl"

// Bind group 0 of the surface copy: bucket-sized output and destination.
@group(0) @binding(0) var blit_src: texture_2d<f32>;
@group(0) @binding(1) var<uniform> blit_rect: BlitPass;
