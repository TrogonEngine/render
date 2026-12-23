// The ray-tracing resolve passes (god3.rt_resolve_ao,
// god3.rt_resolve_refl): copy the trace's per-pixel words into the AO map
// (ambient occlusion and sun visibility) and the reflection texture.
#include "frame.wgsl"
#include "rt_resolve_pass.wgsl"
#include "fullscreen.wgsl"

@vertex
fn vs_main(@builtin(vertex_index) i: u32) -> @builtin(position) vec4<f32> {
    return fullscreen(i, 0.0);
}

fn view_z(p: vec2<i32>) -> f32 {
    let d = textureLoad(rt_resolve_depth, p, 0);
    let v = frame.inv_proj * vec4<f32>(0.0, 0.0, max(d, 1e-7), 1.0);
    return v.z / v.w;
}

// The trace's cells: a half-resolution grid, each for the top-left pixel
// of its 2x2 block. A pixel takes the cells around it whose traced pixel's
// depth is within 2% of its own, weighted by distance.
fn gather(pos: vec4<f32>, reach: i32) -> vec4<f32> {
    let w = i32(frame.viewport.x);
    let h = i32(frame.viewport.y);
    let cw = (w + 1) / 2;
    let ch = (h + 1) / 2;
    let c = vec2<i32>(pos.xy);
    let z = view_z(c);
    let home = c / 2;
    var refl = vec4<f32>(0.0);
    var weight = 0.0;
    for (var dy = -reach; dy <= reach; dy = dy + 1) {
        for (var dx = -reach; dx <= reach; dx = dx + 1) {
            let cell = home + vec2<i32>(dx, dy);
            if (cell.x < 0 || cell.y < 0 || cell.x >= cw || cell.y >= ch) {
                continue;
            }
            let traced = min(cell * 2, vec2<i32>(w - 1, h - 1));
            let near = max(0.0, 1.0 - abs(view_z(traced) - z) / (0.02 * abs(z) + 1e-4));
            let off = vec2<f32>(traced - c);
            let k = near / (1.0 + dot(off, off) * 0.1);
            let i = u32(cell.y * cw + cell.x) * 3u;
            refl += vec4<f32>(unpack2x16float(rt_result[i + 1u]), unpack2x16float(rt_result[i + 2u])) * k;
            weight = weight + k;
        }
    }
    if (weight <= 0.0) {
        // No neighbour on this surface: the nearest cell.
        let i = u32(min(home.y, ch - 1) * cw + min(home.x, cw - 1)) * 3u;
        return vec4<f32>(unpack2x16float(rt_result[i + 1u]), unpack2x16float(rt_result[i + 2u]));
    }
    return refl / weight;
}

fn view_pos(px: vec2<i32>) -> vec3<f32> {
    let q = clamp(px, vec2<i32>(0), vec2<i32>(frame.viewport.xy) - vec2<i32>(1));
    let uv = (vec2<f32>(q) + 0.5) * frame.viewport.zw;
    let v = frame.inv_proj * vec4<f32>(uv.x * 2.0 - 1.0, 1.0 - uv.y * 2.0, max(textureLoad(rt_resolve_depth, q, 0), 1e-7), 1.0);
    return v.xyz / v.w;
}

// The view-space difference to a neighbour, on the side closer in depth.
fn slope(p: vec3<f32>, px: vec2<i32>, step: vec2<i32>) -> vec3<f32> {
    let a = view_pos(px + step) - p;
    let b = p - view_pos(px - step);
    return select(a, b, dot(a, a) <= 0.0 || (dot(b, b) > 0.0 && abs(b.z) < abs(a.z)));
}

// Ambient occlusion and sun visibility: the mean over four by four cells of
// the pixel's own surface. The window's flanks add up to one across its
// period, so every pixel weighs the trace's sixteen sample sets equally.
@fragment
fn fs_ao(@builtin(position) pos: vec4<f32>) -> @location(0) vec4<f32> {
    let size = vec2<i32>(frame.viewport.xy);
    let cells = (size + vec2<i32>(1)) / 2;
    let px = vec2<i32>(pos.xy);
    let p = view_pos(px);
    let across = cross(slope(p, px, vec2<i32>(0, 1)), slope(p, px, vec2<i32>(1, 0)));
    let n = across / max(length(across), 1e-20);
    let home = px / 2;
    let f = vec2<f32>(px - home * 2) * 0.5;
    var sum = vec2<f32>(0.0);
    var weight = 0.0;
    for (var y = -2; y <= 3; y++) {
        for (var x = -2; x <= 3; x++) {
            let cell = home + vec2<i32>(x, y);
            let side = clamp(2.5 - abs(vec2<f32>(f32(x), f32(y)) - f), vec2<f32>(0.0), vec2<f32>(1.0));
            let area = side.x * side.y;
            if (area <= 0.0 || any(cell < vec2<i32>(0)) || any(cell >= cells)) { continue; }
            let d = view_pos(min(cell * 2, size - vec2<i32>(1))) - p;
            let w = area * max(0.0, 1.0 - abs(dot(d, n)) / (0.01 * abs(p.z) + 0.002));
            sum += unpack4x8unorm(rt_result[u32(cell.y * cells.x + cell.x) * 3u]).xy * w;
            weight += w;
        }
    }
    if (weight <= 0.001) {
        let cell = min(home, cells - vec2<i32>(1));
        return vec4<f32>(unpack4x8unorm(rt_result[u32(cell.y * cells.x + cell.x) * 3u]).xy, 0.0, 1.0);
    }
    return vec4<f32>(sum / weight, 0.0, 1.0);
}

// Reflections, upsampled from the nearest cells.
@fragment
fn fs_refl(@builtin(position) pos: vec4<f32>) -> @location(0) vec4<f32> {
    return gather(pos, 1);
}
