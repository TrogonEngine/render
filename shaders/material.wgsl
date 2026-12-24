#include "types.wgsl"

// Bind group 2: one material.
@group(2) @binding(0) var<uniform> material: Material;
@group(2) @binding(1) var base_color_tex: texture_2d<f32>;
@group(2) @binding(2) var metal_rough_tex: texture_2d<f32>;
@group(2) @binding(3) var normal_tex: texture_2d<f32>;
@group(2) @binding(4) var occlusion_tex: texture_2d<f32>;
@group(2) @binding(5) var emissive_tex: texture_2d<f32>;
@group(2) @binding(6) var material_sampler: sampler;

// Neural base maps can bind an R8 coverage chain to the usual colour
// slot. Use the same sampler and channel for every visibility test.
fn material_alpha(uv: vec2<f32>) -> f32 {
    let sample = textureSample(base_color_tex, material_sampler, uv);
    return select(sample.a, sample.r, (material.uv_sets.w & 8u) != 0u);
}
