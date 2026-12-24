// Bind group 0 of the copy that a frame draws.
@group(0) @binding(0) var<storage, read> shown_from: array<vec4<f32>>;
@group(0) @binding(1) var<storage, read_write> shown: array<vec4<f32>>;
