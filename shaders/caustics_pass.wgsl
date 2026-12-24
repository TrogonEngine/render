// Bind group 1 of the passes that splat photons and add caustics.
@group(1) @binding(0) var<storage, read> caustic_memory: array<u32>;
@group(1) @binding(1) var caustic_surface: texture_2d<f32>;
@group(1) @binding(2) var caustic_depth: texture_depth_2d;
