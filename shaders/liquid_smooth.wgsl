// Smooths the depth of the spheres into a surface: Truong and Yuksel 2018, A
// Narrow-Range Filter for Screen-Space Fluid Rendering. Depths that lie far
// behind do not count, those far in front only as far as the range, so that
// the edge of a splash stays sharp.
#include "frame.wgsl"
#include "ao_pass.wgsl"
#include "liquid_pass.wgsl"
#include "liquid_look.wgsl"
#include "liquid_view.wgsl"

@vertex
fn vs_main(@builtin(vertex_index) i: u32) -> @builtin(position) vec4<f32> {
    return liquid_rect(i);
}

// The part of a neighbour's depth within a range, and how much it counts. It
// fades with the distance to the range: a hard limit would leave pixels next
// to each other with different surfaces.
fn liquid_within(d: f32, lo: f32, hi: f32, size: f32) -> vec2<f32> {
    if (d <= 0.0) { return vec2<f32>(0.0); }
    let z = LIQUID_NEAR / d;
    let kept = clamp(z, lo, hi);
    let over = 1.0 - min(abs(z - kept) / (2.0 * size), 1.0);
    return vec2<f32>(LIQUID_NEAR / kept, over * over);
}

// Both sides count, so that a surface that tilts stays tilted. Along an edge,
// where one is missing, the other counts for less.
fn liquid_pair(a: f32, b: f32) -> vec2<f32> {
    return mix(vec2<f32>(min(a, b)), vec2<f32>(a, b), 0.4);
}

fn liquid_smooth(pixel: vec2<i32>, step: vec2<i32>) -> f32 {
    let mine = textureLoad(liquid_depth, pixel, 0);
    if (mine <= 0.0) { discard; }
    let z = LIQUID_NEAR / mine;
    let size = liquid.look.x;
    // Pixels that a few radii cover.
    let reach = clamp(3.4 * size * frame.proj[1][1] * 0.5 * frame.viewport.y / z, 2.0, 40.0);
    var lo = z - 0.8 * size;
    var hi = z + 0.8 * size;
    let last = vec2<i32>(frame.viewport.xy) - 1;
    // One over the distance changes evenly across a plane, distance does not.
    var sum = mine;
    var total = 1.0;
    var stride = 1;
    for (var k = 1; f32(k) <= reach; k += stride) {
        // Each pixel near, fewer far out: equal steps would leave a comb.
        stride = 1 + k / 5;
        let s = f32(k) / reach;
        let qa = pixel + step * k;
        let qb = pixel - step * k;
        if (any(qa < vec2<i32>(0)) || any(qb < vec2<i32>(0)) || any(qa > last) || any(qb > last)) { break; }
        let a = liquid_within(textureLoad(liquid_depth, qa, 0), lo, hi, size);
        let b = liquid_within(textureLoad(liquid_depth, qb, 0), lo, hi, size);
        let w = liquid_pair(a.y, b.y) * (exp(-3.2 * s * s) * f32(stride));
        // The range follows a slope outwards.
        if (a.y > 0.0) {
            lo = min(lo, LIQUID_NEAR / a.x - 0.6 * size);
            hi = max(hi, LIQUID_NEAR / a.x + 0.6 * size);
        }
        if (b.y > 0.0) {
            lo = min(lo, LIQUID_NEAR / b.x - 0.6 * size);
            hi = max(hi, LIQUID_NEAR / b.x + 0.6 * size);
        }
        sum += w.x * a.x + w.y * b.x;
        total += w.x + w.y;
    }
    return sum / total;
}

@fragment
fn fs_across(@builtin(position) pos: vec4<f32>) -> @builtin(frag_depth) f32 {
    return liquid_smooth(vec2<i32>(pos.xy), vec2<i32>(1, 0));
}
@fragment
fn fs_down(@builtin(position) pos: vec4<f32>) -> @builtin(frag_depth) f32 {
    return liquid_smooth(vec2<i32>(pos.xy), vec2<i32>(0, 1));
}

// Takes away what the two directions left: streaks and single pixels.
@fragment
fn fs_tidy(@builtin(position) pos: vec4<f32>) -> @builtin(frag_depth) f32 {
    let pixel = vec2<i32>(pos.xy);
    let mine = textureLoad(liquid_depth, pixel, 0);
    if (mine <= 0.0) { discard; }
    let z = LIQUID_NEAR / mine;
    let size = liquid.look.x;
    let last = vec2<i32>(frame.viewport.xy) - 1;
    let stride = clamp(i32(0.35 * size * frame.proj[1][1] * 0.5 * frame.viewport.y / z), 1, 5);
    var sum = mine;
    var total = 1.0;
    for (var k = 1; k <= 12; k++) {
        // Half of the 24 around it: each stands for its opposite too.
        let q = vec2<i32>((k + 2) % 5 - 2, (k + 2) / 5) * stride;
        let a = pixel + q;
        let b = pixel - q;
        if (any(a < vec2<i32>(0)) || any(b < vec2<i32>(0)) || any(a > last) || any(b > last)) { continue; }
        let reach = size * (0.8 + 0.6 * f32(max(abs(q.x), abs(q.y))) / f32(stride));
        let va = liquid_within(textureLoad(liquid_depth, a, 0), z - reach, z + reach, size);
        let vb = liquid_within(textureLoad(liquid_depth, b, 0), z - reach, z + reach, size);
        let w = liquid_pair(va.y, vb.y) * exp(-0.25 * f32(dot(q, q)) / f32(stride * stride));
        sum += w.x * va.x + w.y * vb.x;
        total += w.x + w.y;
    }
    return sum / total;
}
