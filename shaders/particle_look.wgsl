// Bind group 2 of the particle pipelines: the texture of the look being
// drawn (a white texel for looks without one).
@group(2) @binding(0) var look_texture: texture_2d<f32>;
@group(2) @binding(1) var look_sampler: sampler;
