// Bind group 1 of the pass that adds traced lighting to the picture.
@group(1) @binding(0) var<storage, read> path_result: array<u32>;
@group(1) @binding(1) var path_surface_map: texture_2d<f32>;
