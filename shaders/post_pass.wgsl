// Bind group 1 of the tone-mapping pass.
@group(1) @binding(0) var hdr: texture_2d<f32>;
@group(1) @binding(1) var bloom: texture_2d<f32>; // the bloom chain's first level, half size
@group(1) @binding(2) var post_sampler: sampler;
@group(1) @binding(3) var prompt: texture_2d<f32>;
@group(1) @binding(4) var fog_depth: texture_depth_2d;
@group(1) @binding(5) var fog_shadows: texture_depth_2d_array;
@group(1) @binding(6) var fog_compare: sampler_comparison;
@group(1) @binding(7) var air_buffer: texture_2d<f32>;
@group(1) @binding(8) var auto_exposure: texture_2d<f32>; // one texel, in EV (LENS)
@group(1) @binding(9) var<storage,read> smoke_volume: array<vec4<f32>>;
// The lighting tables, for the pictures of lights in the fog (light_image.wgsl).
@group(1) @binding(10) var<storage,read> ltc_table: array<vec4<u32>>;
// The fog volumes' light and transmittance from the camera (fog_grid.wgsl).
@group(1) @binding(11) var fog_atlas: texture_2d<f32>;
// The shadow of painted clouds (cloud_shadow.wgsl).
@group(1) @binding(12) var cloud_shade_map: texture_2d<f32>;

fn cloud_shade_texel(p: vec2<i32>) -> vec2<f32> { return textureLoad(cloud_shade_map, p, 0).ba; }
