// Bind group 3 of the particle pipelines: what the frame's looks need
// besides their texture.
//
// scene_distance holds, in red, the view distance of the opaque scene at
// each pixel, for soft particles; it is copied from the depth only in
// frames that have one.
@group(3) @binding(0) var scene_distance: texture_2d<f32>;
// particle_looks are two vec4s per look that has a texture, a flipbook or
// soft edges: columns, rows, frames, frames per second; flags (1 loop,
// 2 blend, 4 random, 8 textured), soft distance in metres, heat, 0.
@group(3) @binding(1) var<storage, read> particle_looks: array<vec4<f32>>;
