// Bind group 1 of the exposure and depth-of-field passes.
@group(1) @binding(0) var lens_src: texture_2d<f32>;
@group(1) @binding(1) var lens_depth: texture_depth_2d;
@group(1) @binding(2) var lens_sampler: sampler;
@group(1) @binding(3) var lens_last: texture_2d<f32>; // the exposure of the last frame
