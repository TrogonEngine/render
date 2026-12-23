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
    // A silhouette can split a 2x2 block. Only take the centre sample's
    // guide and unfiltered detail when it belongs to the visible surface.
    let tolerance = 0.02 * abs(z) + 1e-4;
    let guided = frame.reservoir_bank != 0u && abs(view_z(home * 2) - z) < tolerance;
    let center = u32(home.y*cw+home.x)*3u;
    let axis = unpack4x8unorm(rt_result[center]).zw;
    let alpha = unpack2x16float(rt_result[center+2u]).y;
    var moments = vec2<f32>(0.0);
    var g = Gathered(vec2<f32>(0.0), vec4<f32>(0.0));
    var weight = 0.0;
    for (var dy = -reach; dy <= reach; dy = dy + 1) {
        for (var dx = -reach; dx <= reach; dx = dx + 1) {
            let cell = home + vec2<i32>(dx, dy);
            if (cell.x < 0 || cell.y < 0 || cell.x >= cw || cell.y >= ch) {
                continue;
            }
            let traced = min(cell * 2, vec2<i32>(w - 1, h - 1));
            let near = max(0.0, 1.0 - abs(view_z(traced) - z) / tolerance);
            let off = vec2<f32>(traced - c);
            var k = near / (1.0 + dot(off, off) * 0.1);
            let i = u32(cell.y * cw + cell.x) * 3u;
            if (guided) {
                let slope = unpack4x8unorm(rt_result[i]).zw-axis;
                k *= 1.0-smoothstep(0.001,0.032,dot(slope,slope));
            }
            if (want_refl) {
                let tap = vec4<f32>(unpack2x16float(rt_result[i + 1u]), unpack2x16float(rt_result[i + 2u]));
                if (guided) {
                    k *= 1.0-smoothstep(0.02,0.45,abs(tap.a-alpha));
                    let lum = dot(tap.rgb,vec3<f32>(0.2126,0.7152,0.0722));
                    moments += k*vec2<f32>(lum,lum*lum);
                }
                g.refl += tap*k;
            } else {
                g.ao_sun = g.ao_sun + unpack4x8unorm(rt_result[i]).xy * k;
            }
            weight = weight + k;
        }
    }
    if (weight <= 0.0) {
        if (frame.reservoir_bank != 0u) {
            return Gathered(vec2<f32>(1.0), vec4<f32>(0.0));
        }
        // No neighbour on this surface: the nearest cell.
        let i = u32(min(home.y, ch - 1) * cw + min(home.x, cw - 1)) * 3u;
        return Gathered(unpack4x8unorm(rt_result[i]).xy,
            vec4<f32>(unpack2x16float(rt_result[i + 1u]), unpack2x16float(rt_result[i + 2u])));
    }
    g.ao_sun = g.ao_sun / weight;
    g.refl = g.refl / weight;
    if (want_refl && guided) {
        // Preserve resolved features in quiet regions. Increase the filter
        // radius for noisy estimates and winsorize isolated bright samples.
        moments /= weight;
        let sigma = sqrt(max(0.0,moments.y-moments.x*moments.x));
        let raw = vec4<f32>(unpack2x16float(rt_result[center+1u]),unpack2x16float(rt_result[center+2u]));
        let lum = dot(raw.rgb,vec3<f32>(0.2126,0.7152,0.0722));
        let ceiling = moments.x+1.5*sigma+0.01;
        let clipped = vec4<f32>(raw.rgb*min(1.0,ceiling/max(lum,0.001)),raw.a);
        let noise = sigma/(0.015+moments.x);
        g.refl = mix(clipped,g.refl,0.38+0.6*smoothstep(0.08,0.65,noise));
    }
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
    return gather(pos, select(1,2,frame.reservoir_bank!=0u), true).refl;
}
