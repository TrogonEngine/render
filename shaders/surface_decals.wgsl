// Extend the receiver material, leaving group 3 for animated vertices.
// Sharing the five material maps
// between boxes keeps the lit pass within the 16 sampled texture limit.
@group(2) @binding(7) var<uniform> projections: SurfaceDecals;
@group(2) @binding(8) var<uniform> coating: Material;
@group(2) @binding(9) var coating_base: texture_2d<f32>;
@group(2) @binding(10) var coating_mr: texture_2d<f32>;
@group(2) @binding(11) var coating_normal: texture_2d<f32>;
@group(2) @binding(12) var coating_ao: texture_2d<f32>;
@group(2) @binding(13) var coating_glow: texture_2d<f32>;

// Each map has its own dimensions. In particular, a neutral 1x1 base
// texture must never pin the normal and roughness samples to their centre.
fn coating_uv(uv: vec2<f32>, region:vec4<f32>, footprint: vec2<f32>, size: vec2<u32>) -> vec2<f32> {
    let texel = 1.0 / vec2<f32>(size);
    let inset = min(0.5 * max(texel, footprint), region.zw*0.5);
    return region.xy+clamp(uv*region.zw, inset, region.zw - inset);
}
