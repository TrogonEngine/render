// The bilateral grid of local exposure (Chen, Paris and Durand, "Real-time
// edge-aware image processing with the bilateral grid", 2007): the picture in
// 32 by 18 tiles and 16 slices of brightness, one EV each. A cell holds the
// mean log brightness of its tile's pixels that are about as bright as its
// slice. So a dark wall and the window in it never mix, and no halo shows
// between them. The slices lie side by side.
#include "frame.wgsl"
#include "look_light_pass.wgsl"
#include "fullscreen.wgsl"

const ACROSS: i32 = 32;
const DOWN: i32 = 18;
const SLICES: i32 = 16;

@vertex
fn vs_main(@builtin(vertex_index) i: u32) -> @builtin(position) vec4<f32> {
    return fullscreen(i, 0.0);
}

// fs_cells: x the sum of log2 brightness, y how many pixels, both over the
// tile's pixels.
@fragment
fn fs_cells(@builtin(position) pos: vec4<f32>) -> @location(0) vec4<f32> {
    let slice = i32(pos.x) / ACROSS;
    let tile = vec2<i32>(i32(pos.x) % ACROSS, i32(pos.y));
    let size = vec2<i32>(round(1.0 / look.small_size.xy));
    let grid = vec2<i32>(ACROSS, DOWN);
    let first = min(tile * size / grid, size - 1);
    let last = max((tile + 1) * size / grid, first + 1);
    var sum = vec2<f32>(0.0);
    for (var y = first.y; y < last.y; y = y + 1) {
        for (var x = first.x; x < last.x; x = x + 1) {
            let c = textureLoad(light_from, vec2<i32>(x, y), 0).rgb;
            let l = log2(max(dot(c, vec3<f32>(0.2126, 0.7152, 0.0722)), 0.000244));
            let w = max(1.0 - abs(clamp(l + 12.0, 0.0, 15.0) - f32(slice)), 0.0);
            sum += vec2<f32>(l, 1.0) * w;
        }
    }
    let area = (last - first).x * (last - first).y;
    return vec4<f32>(sum / f32(area), 0.0, 1.0);
}

fn cell(slice: i32, tile: vec2<i32>) -> vec2<f32> {
    let t = clamp(tile, vec2<i32>(0), vec2<i32>(ACROSS, DOWN) - 1);
    return textureLoad(light_from, vec2<i32>(slice * ACROSS + t.x, t.y), 0).xy;
}

@fragment
fn fs_blur(@builtin(position) pos: vec4<f32>) -> @location(0) vec4<f32> {
    let slice = i32(pos.x) / ACROSS;
    let tile = vec2<i32>(i32(pos.x) % ACROSS, i32(pos.y));
    var sum = vec2<f32>(0.0);
    for (var z = -1; z <= 1; z = z + 1) {
        if (slice + z < 0 || slice + z >= SLICES) { continue; }
        for (var y = -3; y <= 3; y = y + 1) {
            for (var x = -3; x <= 3; x = x + 1) {
                sum += cell(slice + z, tile + vec2<i32>(x, y)) * exp(-f32(x * x + y * y) / 5.0 - f32(z * z) * 0.9);
            }
        }
    }
    return vec4<f32>(sum, 0.0, 1.0);
}
