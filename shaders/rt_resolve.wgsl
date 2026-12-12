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
struct Gathered {
    ao_sun: vec2<f32>,
    refl: vec4<f32>,
};

fn gather(pos: vec4<f32>, reach: i32, want_refl: bool) -> Gathered {
    let w = i32(frame.viewport.x);
    let h = i32(frame.viewport.y);
    let cw = (w + 1) / 2;
    let ch = (h + 1) / 2;
    let c = vec2<i32>(pos.xy);
    let z = view_z(c);
    let home = c / 2;
    var g = Gathered(vec2<f32>(0.0), vec4<f32>(0.0));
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
            if (want_refl) {
                g.refl = g.refl + vec4<f32>(unpack2x16float(rt_result[i + 1u]), unpack2x16float(rt_result[i + 2u])) * k;
            } else {
                g.ao_sun = g.ao_sun + unpack4x8unorm(rt_result[i]).xy * k;
            }
            weight = weight + k;
        }
    }
    if (weight <= 0.0) {
        // No neighbour on this surface: the nearest cell.
        let i = u32(min(home.y, ch - 1) * cw + min(home.x, cw - 1)) * 3u;
        return Gathered(unpack4x8unorm(rt_result[i]).xy,
            vec4<f32>(unpack2x16float(rt_result[i + 1u]), unpack2x16float(rt_result[i + 2u])));
    }
    g.ao_sun = g.ao_sun / weight;
    g.refl = g.refl / weight;
    return g;
}

// Ambient occlusion and sun visibility, filtered over about 6x6 pixels.
@fragment
fn fs_ao(@builtin(position) pos: vec4<f32>) -> @location(0) vec4<f32> {
    return vec4<f32>(gather(pos, 2, false).ao_sun, 0.0, 1.0);
}

// Reflections, upsampled from the nearest cells.
@fragment
fn fs_refl(@builtin(position) pos: vec4<f32>) -> @location(0) vec4<f32> {
    return gather(pos, 1, true).refl;
}
