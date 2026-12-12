// Bloom (god3.bloom_down, god3.bloom_up): a chain of half-size levels.
// Down-sampling uses the 13-tap filter of Jimenez (Next Generation Post
// Processing in Call of Duty: Advanced Warfare, 2014), the first step with
// a Karis average so single bright pixels do not flicker; up-sampling
// uses a 3x3 tent and adds into the next larger level. Tone mapping mixes
// the first level into the image by frame.post.x. There is no threshold:
// below the input cap every pixel contributes, which keeps the
// image's energy (bright and emissive surfaces glow, dim ones barely).
// Feature key of bloom_down: FIRST (the Karis average, from the HDR image).
#include "frame.wgsl"
#include "bloom_pass.wgsl"
#include "fullscreen.wgsl"

@vertex
fn vs_main(@builtin(vertex_index) i: u32) -> @builtin(position) vec4<f32> {
    return fullscreen(i, 0.0);
}

// tap samples the source at p, in source texels, moved by (dx, dy) texels
// and kept inside the source's drawn part: its texture is larger than
// the part drawn (size buckets), and the clamp is clamp-to-edge there.
fn tap(p: vec2<f32>, dx: f32, dy: f32) -> vec3<f32> {
    let q = clamp(p + vec2<f32>(dx, dy), bloom_step.bounds.xy, bloom_step.bounds.zw);
    let c = textureSampleLevel(bloom_src, bloom_sampler, q * bloom_step.texel.xy, 0.0).rgb;
#ifdef FIRST
    // Limit only the incoming HDR taps, before the Karis boxes. Scale
    // all channels together so saturated lamps retain their hue.
    return c * (128.0 / max(128.0, max(c.r, max(c.g, c.b))));
#else
    return c;
#endif
}

fn luma_weight(c: vec3<f32>) -> f32 {
    return 1.0 / (1.0 + dot(c, vec3<f32>(0.2126, 0.7152, 0.0722)));
}

@fragment
fn fs_down(@builtin(position) pos: vec4<f32>) -> @location(0) vec4<f32> {
    let uv = pos.xy * bloom_step.texel.zw; // in source texels
    let a = tap(uv, -2.0, -2.0);
    let b = tap(uv, 0.0, -2.0);
    let c = tap(uv, 2.0, -2.0);
    let d = tap(uv, -2.0, 0.0);
    let e = tap(uv, 0.0, 0.0);
    let f = tap(uv, 2.0, 0.0);
    let g = tap(uv, -2.0, 2.0);
    let h = tap(uv, 0.0, 2.0);
    let i = tap(uv, 2.0, 2.0);
    let j = tap(uv, -1.0, -1.0);
    let k = tap(uv, 1.0, -1.0);
    let l = tap(uv, -1.0, 1.0);
    let m = tap(uv, 1.0, 1.0);
#ifdef FIRST
    // Five boxes, each weighted by its inverse brightness.
    let g0 = (j + k + l + m) * 0.25;
    let g1 = (a + b + d + e) * 0.25;
    let g2 = (b + c + e + f) * 0.25;
    let g3 = (d + e + g + h) * 0.25;
    let g4 = (e + f + h + i) * 0.25;
    let w0 = luma_weight(g0) * 0.5;
    let w1 = luma_weight(g1) * 0.125;
    let w2 = luma_weight(g2) * 0.125;
    let w3 = luma_weight(g3) * 0.125;
    let w4 = luma_weight(g4) * 0.125;
    var out = (g0 * w0 + g1 * w1 + g2 * w2 + g3 * w3 + g4 * w4) / (w0 + w1 + w2 + w3 + w4);
    out = max(out, vec3<f32>(0.0)); // NaN and negative guard
#else
    let out = e * 0.125 + (a + c + g + i) * 0.03125 + (b + d + f + h) * 0.0625 + (j + k + l + m) * 0.125;
#endif
    return vec4<f32>(out, 1.0);
}

@fragment
fn fs_up(@builtin(position) pos: vec4<f32>) -> @location(0) vec4<f32> {
    let uv = pos.xy * bloom_step.texel.zw; // in source texels
    var s = tap(uv, 0.0, 0.0) * 4.0;
    s += (tap(uv, -1.0, 0.0) + tap(uv, 1.0, 0.0) + tap(uv, 0.0, -1.0) + tap(uv, 0.0, 1.0)) * 2.0;
    s += tap(uv, -1.0, -1.0) + tap(uv, 1.0, -1.0) + tap(uv, -1.0, 1.0) + tap(uv, 1.0, 1.0);
    return vec4<f32>(s / 16.0, 1.0);
}
