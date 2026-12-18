// Graded scene, original opaque depth and previous colour with packed depth.
@group(1) @binding(0) var taa_scene: texture_2d<f32>;
@group(1) @binding(1) var taa_depth: texture_depth_2d;
@group(1) @binding(3) var taa_motion: texture_2d<f32>;
@group(1) @binding(2) var taa_previous: texture_2d<f32>;
