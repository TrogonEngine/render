// Shading rates (god3.shading_rate): one texel for each tile of the screen,
// which says how many pixels of the opaque scene share one run of the material.
// The last frame shows how much detail a tile has. Where the error of coarser
// shading is below what an eye notices at that brightness, the tile gets it.
// Detail that moves is blurred on the retina, so there the limit is higher.
//
// A tile that was coarse shows less detail than there is, and would never get
// it back. So a tile only becomes coarser right after a frame that shaded all
// its pixels, and in every eighth frame each tile does that.
//
// Yang, Zhdan, Kilgariff, Lum, Zhang, Johnson and Rydgard, "Visually Lossless
// Content and Motion Adaptive Shading in Games", 2019. The names below: E is
// the error of half the rate, b_h and b_q scale it with the speed.
#include "frame.wgsl"
#include "shading_rate_pass.wgsl"

const REFRESH: u32 = 8u; // rateRefresh in shading_rate.go
const AMBIENT_LUMA: f32 = 0.05; // the light of the room on the screen

@vertex
fn vs_main(@builtin(vertex_index) i: u32) -> @builtin(position) vec4<f32> {
    return vec4<f32>(f32(i & 1u) * 4.0 - 1.0, f32(i >> 1u) * 4.0 - 1.0, 0.0, 1.0);
}

// How bright the screen shows a pixel of the last frame, from 0 to 1, in steps
// that look even.
fn shown_luma(p: vec2<i32>, gain: f32, last: vec2<i32>) -> f32 {
    let c = textureLoad(rate_scene, clamp(p, vec2<i32>(0), last), 0).rgb;
    let l = max(dot(c, vec3<f32>(0.2126, 0.7152, 0.0722)) * gain, 0.0);
    return sqrt(l / (1.0 + l));
}

// The step of the rate on one axis: 0 for full, 1 for half, 2 for a quarter.
fn rate_step(error: f32, speed: f32, limit: f32) -> u32 {
    let b_h = pow(1.0 / (1.0 + pow(1.05 * speed, 3.1)), 0.35);
    let b_q = 2.13 * pow(1.0 / (1.0 + pow(0.55 * speed, 2.41)), 0.49);
    if (error * b_q < limit) { return 2u; }
    return select(0u, 1u, error * b_h < limit);
}

@fragment
fn fs_main(@builtin(position) at: vec4<f32>) -> @location(0) u32 {
    let here = vec2<u32>(at.xy);
    let rate = tile_rate(at);
    rate_kept[kept_at(here, rates.tile.w)] = rate;
    return rate;
}

fn kept_at(tile: vec2<u32>, odd: u32) -> u32 {
    let across = (u32(frame.target_size.x) + rates.tile.x - 1u) / rates.tile.x;
    return (tile.y * across + tile.x) * 2u + odd;
}

fn tile_rate(at: vec4<f32>) -> u32 {
    let here = vec2<u32>(at.xy);
    if ((here.x * 3u + here.y * 5u + rates.tile.z) % REFRESH == 0u) { return 0u; }
    let last = vec2<i32>(frame.viewport.xy) - 1;
    let tile = vec2<f32>(rates.tile.xy);
    let origin = floor(at.xy) * tile;
    // The nearest of five depths moves the tile.
    let middle = min(origin + 0.5 * tile, frame.viewport.xy - 0.5);
    var depth = textureLoad(rate_depth, vec2<i32>(middle), 0);
    for (var i = 0u; i < 4u; i++) {
        let p = origin + tile * (0.125 + 0.75 * vec2<f32>(f32(i & 1u), f32(i >> 1u)));
        depth = max(depth, textureLoad(rate_depth, min(vec2<i32>(p), last), 0));
    }
    let uv = middle * frame.viewport.zw;
    let before = rates.to_last * vec4<f32>(uv.x * 2.0 - 1.0, 1.0 - uv.y * 2.0, depth, 1.0);
    if (before.w <= 0.0) { return 0u; }
    let ndc = before.xy / before.w;
    if (any(abs(ndc) > vec2<f32>(1.0))) { return 0u; } // it was not in the picture
    let moved = middle - vec2<f32>(0.5 + 0.5 * ndc.x, 0.5 - 0.5 * ndc.y) * frame.viewport.xy;

    var gain = rates.info.z;
    if (rates.info.y > 0.5) { gain *= exp2(textureLoad(rate_exposure, vec2<i32>(0), 0).r); }
    let start = vec2<i32>(round(origin - moved));
    let step = max(vec2<i32>(rates.tile.xy) / 8, vec2<i32>(1));
    var sum = 0.0;
    var squares = vec2<f32>(0.0);
    for (var y = 0; y < 8; y++) {
        for (var x = 0; x < 8; x++) {
            // Every other pair straddles two blocks of a tile that was coarse
            // in the last frame. Pairs inside a block would hide its detail.
            let p = start + vec2<i32>(x, y) * step + vec2<i32>(y & 1, x & 1);
            let l = shown_luma(p, gain, last);
            let d = vec2<f32>(shown_luma(p + vec2<i32>(1, 0), gain, last), shown_luma(p + vec2<i32>(0, 1), gain, last)) - l;
            sum += l;
            squares += d * d;
        }
    }
    let error = 0.5 * sqrt(squares / 64.0);
    let limit = rates.info.x * (sum / 64.0 + AMBIENT_LUMA);
    var x = rate_step(error.x, abs(moved.x), limit);
    var y = rate_step(error.y, abs(moved.y), limit);
    let old = rate_kept[kept_at(vec2<u32>(clamp(middle - moved, vec2<f32>(0.0), frame.viewport.xy - 0.5) / tile), 1u - rates.tile.w)];
    if (old != 0u) {
        x = min(x, old >> 2u);
        y = min(y, old & 3u);
    }
    // There is no 4x1 and no 1x4.
    if (x == 0u) { y = min(y, 1u); }
    if (y == 0u) { x = min(x, 1u); }
    return x * 4u + y;
}
