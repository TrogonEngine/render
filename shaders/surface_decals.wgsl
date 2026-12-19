// The otherwise unused rigid mesh group. Sharing the five material maps
// between boxes keeps the lit pass within the 16 sampled texture limit.
@group(3) @binding(0) var<uniform> projections: SurfaceDecals;
@group(3) @binding(1) var<uniform> coating: Material;
@group(3) @binding(2) var coating_base: texture_2d<f32>;
@group(3) @binding(3) var coating_mr: texture_2d<f32>;
@group(3) @binding(4) var coating_normal: texture_2d<f32>;
@group(3) @binding(5) var coating_ao: texture_2d<f32>;
@group(3) @binding(6) var coating_glow: texture_2d<f32>;

// Each map has its own dimensions. In particular, a neutral 1x1 base
// texture must never pin the normal and roughness samples to their centre.
fn coating_uv(uv: vec2<f32>, footprint: vec2<f32>, size: vec2<u32>) -> vec2<f32> {
    let texel = 1.0 / vec2<f32>(size);
    let inset = min(0.5 * max(texel, footprint), vec2<f32>(0.5));
    return clamp(uv, inset, 1.0 - inset);
}
