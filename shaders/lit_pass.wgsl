// Bind group 1 of the opaque, sky and depth-prepass passes: shadows,
// image-based lighting and ambient occlusion.
@group(1) @binding(0) var shadow_map: texture_depth_2d_array;
@group(1) @binding(1) var shadow_sampler: sampler_comparison;
@group(1) @binding(2) var env_specular: texture_cube_array<f32>;
@group(1) @binding(3) var env_irradiance: texture_cube_array<f32>;
// With painted clouds their shadow is in the other two channels
// (cloud_shade.wgsl): this pass has all the pictures a device must allow.
@group(1) @binding(4) var brdf_lut: texture_2d<f32>;
@group(1) @binding(5) var ao_map: texture_2d<f32>;
@group(1) @binding(6) var clamp_sampler: sampler;
// Each cluster holds the offset and presence mask of up to 32 u32 words.
// A set bit in a word selects one of up to 1,024 lights, brightest first.
@group(1) @binding(7) var<storage, read> lights: array<Light>;
@group(1) @binding(8) var<storage, read> clusters: array<vec2<u32>>;
@group(1) @binding(9) var<storage, read> light_index: array<u32>;
// Ray-traced mirror reflections (rgb, a 1 where a ray hit the scene), when
// frame.soft.w is on.
@group(1) @binding(10) var rt_reflections: texture_2d<f32>;
// The irradiance volume's probes (frame.gi_*): three vec4s each, for red,
// green and blue, the L1 spherical harmonics coefficients c0..c3 of E(n)/pi.
@group(1) @binding(11) var<storage, read> gi_probes: array<vec4<f32>>;
// Local faces address quadrants of the existing depth atlas.
@group(1) @binding(12) var<uniform> shadow_table: ShadowTable;
// The area lights' LTC tables (ltc.go): in layer 0 the terms m00, m02, m20
// and m22 of the inverse transform, in layer 1 the GGX lobe's norm and its
// Fresnel part, by roughness and the square root of 1 - n.v.
// Projector maps follow the LTC entries. Ground columns occupy the tail
// starting at frame.ground_offset, keeping skinned morphs at eight buffers.
@group(1) @binding(13) var<storage, read> ltc_table: array<vec4<u32>>;

fn cloud_shade_texel(p: vec2<i32>) -> vec2<f32> { return textureLoad(brdf_lut, p, 0).ba; }
