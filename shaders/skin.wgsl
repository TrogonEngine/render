// Palette matrices are in model space and include inverse bind transforms.
@group(3) @binding(0) var<storage, read> joints: array<mat4x4<f32>>;
