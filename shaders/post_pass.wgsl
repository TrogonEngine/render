// Bind group 1 of the tone-mapping pass.
@group(1) @binding(0) var hdr: texture_2d<f32>;
@group(1) @binding(1) var bloom: texture_2d<f32>; // the bloom chain's first level, half size
@group(1) @binding(2) var post_sampler: sampler;
@group(1) @binding(3) var prompt: texture_2d<f32>;
@group(1) @binding(4) var auto_exposure: texture_2d<f32>; // one texel, in EV (LENS)
