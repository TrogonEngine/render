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
    // A silhouette can split a 2x2 block. Only take the centre sample's
    // guide and unfiltered detail when it belongs to the visible surface.
    let tolerance = 0.02 * abs(z) + 1e-4;
    let guided = frame.reservoir_bank != 0u && abs(view_z(home * 2) - z) < tolerance;
    let center = u32(home.y*cw+home.x)*3u;
    let axis = unpack4x8unorm(rt_result[center]).zw;
    let alpha = unpack2x16float(rt_result[center+2u]).y;
    var moments = vec2<f32>(0.0);
    var refl = vec4<f32>(0.0);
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
                let bend = unpack4x8unorm(rt_result[i]).zw-axis;
                k *= 1.0-smoothstep(0.001,0.032,dot(bend,bend));
            }
            let tap = vec4<f32>(unpack2x16float(rt_result[i + 1u]), unpack2x16float(rt_result[i + 2u]));
            if (guided) {
                k *= 1.0-smoothstep(0.02,0.45,abs(tap.a-alpha));
                let lum = dot(tap.rgb,vec3<f32>(0.2126,0.7152,0.0722));
                moments += k*vec2<f32>(lum,lum*lum);
            }
            refl += tap*k;
            weight = weight + k;
        }
    }
    if (weight <= 0.0) {
        if (frame.reservoir_bank != 0u) {
            return vec4<f32>(0.0);
        }
        // No neighbour on this surface: the nearest cell.
        let i = u32(min(home.y, ch - 1) * cw + min(home.x, cw - 1)) * 3u;
        return vec4<f32>(unpack2x16float(rt_result[i + 1u]), unpack2x16float(rt_result[i + 2u]));
    }
    refl = refl / weight;
    if (guided) {
        // Preserve resolved features in quiet regions. Increase the filter
        // radius for noisy estimates and winsorize isolated bright samples.
        moments /= weight;
        let sigma = sqrt(max(0.0,moments.y-moments.x*moments.x));
        let raw = vec4<f32>(unpack2x16float(rt_result[center+1u]),unpack2x16float(rt_result[center+2u]));
        let lum = dot(raw.rgb,vec3<f32>(0.2126,0.7152,0.0722));
        let ceiling = moments.x+1.5*sigma+0.01;
        let clipped = vec4<f32>(raw.rgb*min(1.0,ceiling/max(lum,0.001)),raw.a);
        let noise = sigma/(0.015+moments.x);
        refl = mix(clipped,refl,0.38+0.6*smoothstep(0.08,0.65,noise));
    }
    return refl;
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

// The trace casts a sun ray only from surfaces that face the sun, and calls
// the others lit. Next to an edge their cells must not brighten a surface in
// shadow, so this tells the two kinds apart by the normal of the cell.
fn cell_faces(word: u32, sun: vec3<f32>) -> bool {
    let e = unpack4x8unorm(word).zw * 2.0 - 1.0;
    let flat = dot(e, e);
    // A miss stores a normal that is too long.
    return flat < 1.1 && dot(vec3<f32>(e, sqrt(max(0.0, 1.0 - flat))), sun) > 0.0;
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
    let sun = (frame.view * vec4<f32>(-frame.sun_dir.xyz, 0.0)).xyz;
    var sum = 0.0;
    var weight = 0.0;
    var lit = 0.0;
    var lit_weight = 0.0;
    for (var y = -2; y <= 3; y++) {
        for (var x = -2; x <= 3; x++) {
            let cell = home + vec2<i32>(x, y);
            let side = clamp(2.5 - abs(vec2<f32>(f32(x), f32(y)) - f), vec2<f32>(0.0), vec2<f32>(1.0));
            let area = side.x * side.y;
            if (area <= 0.0 || any(cell < vec2<i32>(0)) || any(cell >= cells)) { continue; }
            let d = view_pos(min(cell * 2, size - vec2<i32>(1))) - p;
            let w = area * max(0.0, 1.0 - abs(dot(d, n)) / (0.01 * abs(p.z) + 0.002));
            let word = rt_result[u32(cell.y * cells.x + cell.x) * 3u];
            let traced = unpack4x8unorm(word).xy;
            sum += traced.x * w;
            weight += w;
            // Where the surface has no cell of its own, the sun of another
            // one nearby is a better guess than light.
            let facing = select(0.0, w + 1e-4 * area, cell_faces(word, sun));
            lit += traced.y * facing;
            lit_weight += facing;
        }
    }
    // With none around, keep the light that shines through leaves and cloth.
    let shine = select(1.0, lit / max(lit_weight, 1e-8), lit_weight > 0.0);
    if (weight <= 0.001) {
        let cell = min(home, cells - vec2<i32>(1));
        return vec4<f32>(unpack4x8unorm(rt_result[u32(cell.y * cells.x + cell.x) * 3u]).x, shine, 0.0, 1.0);
    }
    return vec4<f32>(sum / weight, shine, 0.0, 1.0);
}

// Reflections, upsampled from the nearest cells.
@fragment
fn fs_refl(@builtin(position) pos: vec4<f32>) -> @location(0) vec4<f32> {
    return gather(pos, select(1,2,frame.reservoir_bank!=0u));
}
