// Bind group 1 of the filter stages of traced lighting.
@group(1) @binding(0) var<storage, read_write> path_data: array<u32>;
// The trained network's weights, or one unused vector.
@group(1) @binding(1) var<storage, read> path_weights: array<vec4<f32>>;
// What the network chose for each pixel (path_neural.wgsl), or unused.
@group(1) @binding(2) var<storage, read_write> path_net: array<u32>;
