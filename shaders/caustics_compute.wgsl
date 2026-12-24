// Bind group 1 of the pass that accumulates caustics over frames.
@group(1) @binding(0) var<storage, read_write> caustic_data: array<u32>;
@group(1) @binding(1) var caustic_splats: texture_2d<f32>;
@group(1) @binding(2) var caustic_scene: texture_depth_2d;
