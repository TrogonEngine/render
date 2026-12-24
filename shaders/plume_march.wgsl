// Draws all volumes that overlap in one march, so that each hides and lights
// the others in the right order. A draw covers a slab of depth: the
// transparent surfaces inside a volume are drawn between slabs.
#include "frame.wgsl"
#include "lit_pass.wgsl"
#include "plume_pass.wgsl"
#include "plume_sample.wgsl"
#include "fog.wgsl"

struct PlumeOut {
    @builtin(position) clip: vec4<f32>,
    @location(0) @interpolate(flat) slab: vec4<u32>, // nearest and farthest depth, which volumes, frame
};

@vertex
fn vs_main(@builtin(vertex_index) i: u32, @location(0) slab: vec4<u32>, @location(1) rect: vec4<f32>) -> PlumeOut {
    var corner = array<vec2<f32>, 6>(vec2<f32>(0.0, 0.0), vec2<f32>(1.0, 0.0), vec2<f32>(1.0, 1.0),
        vec2<f32>(0.0, 0.0), vec2<f32>(1.0, 1.0), vec2<f32>(0.0, 1.0));
    var out: PlumeOut;
    out.clip = vec4<f32>(mix(rect.xy, rect.zw, corner[i]), 0.0, 1.0);
    out.slab = slab;
    return out;
}

struct PlumeLight { sun: f32, sky: f32, glow: vec3<f32> };

fn plume_unpack(v: u32) -> vec3<f32> {
    return vec3<f32>(vec3<u32>(v & 511u, (v >> 9u) & 511u, (v >> 18u) & 511u)) * exp2(f32(v >> 27u) - 24.0);
}

fn plume_lit(i: u32, c: vec3<f32>) -> PlumeLight {
    let n = plumes.count.z;
    let p = clamp(c / plumes.items[i].lattice.xyz, vec3<f32>(0.0), vec3<f32>(1.0)) * f32(n - 1u);
    let base = min(vec3<u32>(p), vec3<u32>(n - 2u));
    let f = p - vec3<f32>(base);
    var out: PlumeLight;
    for (var k = 0u; k < 8u; k++) {
        let corner = vec3<u32>(k & 1u, (k >> 1u) & 1u, k >> 2u);
        let w3 = select(1.0 - f, f, corner == vec3<u32>(1u));
        let w = w3.x * w3.y * w3.z;
        let v = base + corner;
        let at = plumes.items[i].place.z + 2u * (v.x + n * (v.y + n * v.z));
        let shade = plume_light[at];
        out.sun += w * f32(shade & 0xffffu) / 65535.0;
        out.sky += w * f32(shade >> 16u) / 65535.0;
        out.glow += w * plume_unpack(plume_light[at + 1u]);
    }
    return out;
}

// The scene's shadow on a point in the air, from one filtered comparison.
fn plume_sunlit(p: vec3<f32>, away: f32) -> f32 {
    var c = 0u;
    while (c < frame.counts.y && away > frame.cascade_splits[c]) { c++; }
    if (frame.sun_dir.w <= 0.0 || c >= frame.counts.y) { return 1.0; }
    let clip = frame.cascades[c] * vec4<f32>(p, 1.0);
    let uv = vec2<f32>(0.5 + 0.5 * clip.x, 0.5 - 0.5 * clip.y);
    if (any(uv < vec2<f32>(0.0)) || any(uv > vec2<f32>(1.0)) || clip.z < 0.0 || clip.z > 1.0) { return 1.0; }
    return textureSampleCompareLevel(shadow_map, shadow_sampler, uv, i32(c), clip.z + frame.shadow.y);
}

fn plume_phase(g: f32, c: f32) -> f32 {
    return (1.0 - g * g) / pow(max(0.01, 1.0 + g * g - 2.0 * g * c), 1.5);
}

@fragment
fn fs_main(in: PlumeOut) -> @location(0) vec4<f32> {
    let px = vec2<i32>(in.clip.xy);
    let depth = textureLoad(plume_scene, px, 0);
    let uv = in.clip.xy * frame.viewport.zw;
    let far = frame.inv_view_proj * vec4<f32>(uv.x * 2.0 - 1.0, 1.0 - uv.y * 2.0, select(0.5, depth, depth > 0.0), 1.0);
    let ray = far.xyz / far.w - frame.camera_pos.xyz;
    let dir = normalize(ray);
    let ahead = -(frame.view * vec4<f32>(dir, 0.0)).z; // depth along the view for each metre of the ray
    let origin = frame.camera_pos.xyz;
    let stop = min(select(1e6, length(ray), depth > 0.0), bitcast<f32>(in.slab.y) / ahead);
    let begin = max(0.0, bitcast<f32>(in.slab.x) / ahead);

    // Intervals of the volumes that this ray meets.
    var ids: array<u32, 8>;
    var spans: array<vec2<f32>, 8>;
    var count = 0u;
    var t = 1e6;
    var end = 0.0;
    for (var i = 0u; i < plumes.count.x && count < 8u; i++) {
        if ((in.slab.z & (1u << i)) == 0u) { continue; }
        let s = plume_span(i, origin, dir);
        let span = vec2<f32>(max(s.x, begin), min(s.y, stop));
        if (span.y <= span.x) { continue; }
        ids[count] = i;
        spans[count] = span;
        count++;
        t = min(t, span.x);
        end = max(end, span.y);
    }
    if (count == 0u) { discard; }

    let toward = -frame.sun_dir.xyz;
    let facing = dot(dir, toward);
    let ambient = textureSampleLevel(env_irradiance, clamp_sampler, vec3<f32>(0.0, 1.0, 0.0), 0, 0.0).rgb * frame.env.x;
    let floor_light = textureSampleLevel(env_irradiance, clamp_sampler, vec3<f32>(0.0, -1.0, 0.0), 0, 0.0).rgb * frame.env.x;
    // Neighbouring pixels start at different depths. The slab keeps the
    // pattern, so that two slabs meet without a seam.
    let noise = fract(52.9829189 * fract(dot(in.clip.xy, vec2<f32>(0.06711056, 0.00583715))) + f32(in.slab.w) * 0.618034);
    let least = (end - t) / 160.0;
    var first = true;
    var thru = 1.0;
    var color = vec3<f32>(0.0);
    var reach = 0.0; // distance, weighted by what is seen there
    for (var n = 0; n < 200 && t < end && thru > 0.004; n++) {
        // The step is a cell of the finest volume here, and grows behind smoke.
        var stride = 1e6;
        var next = 1e6;
        for (var k = 0u; k < count; k++) {
            if (t >= spans[k].y) { continue; }
            if (t < spans[k].x) { next = min(next, spans[k].x - t); continue; }
            stride = min(stride, max(least, plumes.items[ids[k]].range.w * (1.6 - 0.6 * thru)));
        }
        if (stride > 1e5) {
            t += next + 1e-4;
            continue;
        }
        stride = min(min(stride, next + 1e-4), end - t);
        let at = t + stride * noise;
        let p = origin + dir * at;
        var extinction = 0.0;
        var light = vec3<f32>(0.0);
        var skip = 1e6;
        for (var k = 0u; k < count; k++) {
            if (at < spans[k].x || at > spans[k].y) { continue; }
            let i = ids[k];
            let c = plume_cells(i, p);
            let v = plume_at(i, c);
            if (v.empty) {
                // To the far side of the brick.
                let d = plume_turned(i, dir);
                let q = plume_cells(i, origin + dir * t);
                let wall = select(v.brick, v.brick + 8.0, d > vec3<f32>(0.0));
                let way = (wall - q) / select(d, vec3<f32>(1e-7), abs(d) < vec3<f32>(1e-7));
                skip = min(skip, max(stride, min(way.x, min(way.y, way.z))));
                continue;
            }
            skip = 0.0;
            let e = plume_extinction(i, v.value);
            extinction += e;
            light += plume_glow(i, v.value);
            let scatter = plumes.items[i].range.x * v.value.x;
            if (scatter * stride < 1e-4) { continue; }
            let lit = plume_lit(i, c);
            var sun = vec3<f32>(0.0);
            if (lit.sun > 0.002 && plumes.sun.w > 0.0) {
                // The second and third terms stand for light that scattered
                // more than once: less directed and deeper (Wrenninge et al.
                // 2013, Oz: The Great and Volumetric).
                let g = plumes.items[i].albedo.w;
                let phase = plume_phase(g, facing) * lit.sun + 0.5 * plume_phase(g * 0.5, facing) * sqrt(lit.sun) + 0.25 * sqrt(sqrt(lit.sun));
                sun = frame.sun_color.rgb * (0.25 * phase * plume_sunlit(p, at * ahead));
            }
            let sky = mix(floor_light, ambient, 0.75) * (0.12 + 0.88 * lit.sky);
            light += scatter * plumes.items[i].albedo.rgb * (sun + sky + lit.glow);
        }
        if (skip > 0.0 && skip < 1e5) {
            t += min(skip, next) + 1e-4;
            continue;
        }
        let through = exp(-extinction * stride);
        // What thin flames give off counts in full, though they hide nothing.
        let seen = thru * select(stride, (1.0 - through) / max(extinction, 1e-6), extinction * stride > 1e-3);
        color += seen * light;
        reach += thru * (1.0 - through) * at;
        thru *= through;
        t += stride;
    }
    let cover = 1.0 - thru;
    if (cover <= 0.0 && all(color <= vec3<f32>(0.0))) { discard; }
    if (frame.fog.x > 0.0) {
        let mist = fog_cover(dir, reach / max(cover, 1e-4));
        color = mix(color, fog_light(dir) * cover, mist);
    }
    return vec4<f32>(color, cover);
}
