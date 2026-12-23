// A read-only material binding. The same packed chain drives the optional
// decode-on-upload pass and this per-fragment path.
@group(2) @binding(7) var<storage,read> encoded: array<u32>;
#include "neural_model.wgsl"

// Repeat each tap separately, including the neighbours across the seam.
// Filtering is in linear light, after per-texel reconstruction.
fn neural_bilinear(uv: vec2<f32>, info: vec4<u32>) -> vec4<f32> {
    let size = info.zw;
    let pos = fract(uv) * vec2<f32>(size) - vec2<f32>(0.5);
    let f = fract(pos);
    let a = vec2<u32>(vec2<i32>(floor(pos)) + vec2<i32>(size)) % size;
    let b = (a + 1u) % size;
    let x0 = neural_texel(info.x, info.y, a);
    let x1 = neural_texel(info.x, info.y, vec2<u32>(b.x, a.y));
    let y0 = neural_texel(info.x, info.y, vec2<u32>(a.x, b.y));
    let y1 = neural_texel(info.x, info.y, b);
    return mix(mix(x0, x1, f.x), mix(y0, y1, f.x), f.y);
}

fn neural_base_color(uv: vec2<f32>) -> vec4<f32> {
    // Take derivatives before wrapping to avoid blurring repeat boundaries.
    let size = vec2<f32>(f32(encoded[1]), f32(encoded[2]));
    let dx = dpdx(uv) * size;
    let dy = dpdy(uv) * size;
    let last = (encoded[4] & 255u) - 1u;
    let level = min(0.5 * log2(max(1.0, max(dot(dx, dx), dot(dy, dy)))), f32(last));
    let info = neural_level(u32(level));
    let color = neural_bilinear(uv, info);
    if fract(level) == 0.0 { return color; }
    let next_size = max(info.zw / 2u, vec2<u32>(1u));
    let next_base = info.x + 4u * info.y * ((info.w + 3u) / 4u);
    let next = vec4<u32>(next_base, (next_size.x + 3u) / 4u, next_size);
    return mix(color, neural_bilinear(uv, next), fract(level));
}
