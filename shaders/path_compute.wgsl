// Bind group 1 of the filter stages of traced lighting.
@group(1) @binding(0) var<storage, read_write> path_data: array<u32>;
// The trained network's weights, or one unused word.
@group(1) @binding(1) var<storage, read> path_weights: array<u32>;
