// Bind group 1 of the passes that resolve temporal layers. It has the
// numbers of post_pass.wgsl, but only the pictures they read: two of these
// groups fit in the 16 pictures that every device allows a shader.
@group(1) @binding(0) var hdr: texture_2d<f32>;
@group(1) @binding(1) var bloom: texture_2d<f32>;
@group(1) @binding(3) var prompt: texture_2d<f32>;
@group(1) @binding(7) var air_buffer: texture_2d<f32>;
@group(1) @binding(8) var auto_exposure: texture_2d<f32>;
