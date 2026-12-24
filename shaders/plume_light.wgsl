// Lights the volumes by a coarse grid over each: how much sun and sky get
// there through all of them, and the light of lamps and glowing volumes.
// It does not depend on the view.
#include "plume_compute.wgsl"
#include "plume_sample.wgsl"

const PLUME_BLOCKS: u32 = 4u; // emitters along a side of a volume

// What each of 64 blocks of a volume gives off, with its mean opacity.
@compute @workgroup_size(64)
fn cs_plume_glow(@builtin(local_invocation_index) k: u32, @builtin(workgroup_id) group: vec3<u32>) {
    let i = group.x;
    if (i >= plumes.count.x) { return; }
    let block = vec3<f32>(vec3<u32>(k % 4u, (k / 4u) % 4u, k / 16u));
    let size = plumes.items[i].lattice.xyz / f32(PLUME_BLOCKS);
    var sum = vec3<f32>(0.0);
    for (var s = 0u; s < 216u; s++) {
        let at = (vec3<f32>(vec3<u32>(s % 6u, (s / 6u) % 6u, s / 36u)) + 0.5) / 6.0;
        sum += plume_glow(i, plume_at(i, (block + at) * size).value);
    }
    let a = plume_place(i, vec3<f32>(0.0));
    let span = vec3<f32>(distance(a, plume_place(i, vec3<f32>(size.x, 0.0, 0.0))), distance(a, plume_place(i, vec3<f32>(0.0, size.y, 0.0))),
                         distance(a, plume_place(i, vec3<f32>(0.0, 0.0, size.z))));
    sum *= span.x * span.y * span.z / 216.0;
    let to = plumes.items[i].place.w + 4u * k;
    plume_light[to] = bitcast<u32>(sum.x);
    plume_light[to + 1u] = bitcast<u32>(sum.y);
    plume_light[to + 2u] = bitcast<u32>(sum.z);
    plume_light[to + 3u] = bitcast<u32>(max(span.x, max(span.y, span.z)));
}

fn plume_pack(c: vec3<f32>) -> u32 {
    // Nine bits each and a shared exponent of five.
    let v = clamp(c, vec3<f32>(0.0), vec3<f32>(65408.0));
    let top = max(v.x, max(v.y, v.z));
    if (top < 1e-5) { return 0u; }
    let e = clamp(i32(floor(log2(top))) + 16, 0, 31);
    let scale = exp2(f32(e - 24));
    let m = min(vec3<u32>(v / scale + 0.5), vec3<u32>(511u));
    return m.x | (m.y << 9u) | (m.z << 18u) | (u32(e) << 27u);
}

@compute @workgroup_size(64)
fn cs_plume_light(@builtin(global_invocation_id) id: vec3<u32>) {
    let i = id.y;
    let n = plumes.count.z;
    if (i >= plumes.count.x || id.x >= n * n * n) { return; }
    let cell = vec3<u32>(id.x % n, (id.x / n) % n, id.x / (n * n));
    let c = vec3<f32>(cell) / f32(n - 1u) * plumes.items[i].lattice.xyz;
    let p = plume_place(i, c);
    // Neighbours start their steps at different depths, which the filter of
    // the grid averages.
    let jitter = 0.25 + 0.5 * f32((cell.x + cell.y + cell.z) & 1u);

    var sun = 0.0;
    if (plumes.sun.w > 0.0) { sun = exp(-plume_depth(p, plumes.sun.xyz, 1e6, 20.0, jitter)); }
    var sky = 0.4 * exp(-plume_depth(p, vec3<f32>(0.0, 1.0, 0.0), 1e6, 8.0, jitter));
    for (var k = 0u; k < 4u; k++) {
        var side = vec2<f32>(0.62, 0.62);
        if ((k & 1u) != 0u) { side.x = -side.x; }
        if ((k & 2u) != 0u) { side.y = -side.y; }
        sky += 0.15 * exp(-plume_depth(p, vec3<f32>(side.x, 0.48, side.y), 1e6, 6.0, jitter));
    }

    var glow = vec3<f32>(0.0);
    for (var k = 0u; k < plumes.count.y; k++) {
        let lamp = plumes.lamps[k];
        let delta = lamp.position.xyz - p;
        let d2 = max(0.04, dot(delta, delta));
        let f = d2 / (lamp.position.w * lamp.position.w);
        if (f >= 1.0) { continue; }
        let d = sqrt(d2);
        var window = 1.0 - f * f;
        if (lamp.direction.w >= -1.0) {
            window *= clamp((dot(-delta / d, lamp.direction.xyz) - lamp.direction.w) * lamp.color.w, 0.0, 1.0);
        }
        if (window <= 0.0) { continue; }
        glow += lamp.color.rgb * (0.25 * window * window / d2 * exp(-plume_depth(p, delta / d, d, 10.0, jitter)));
    }
    // Light from fire spreads through smoke by scattering again and again,
    // so it dims by less than its straight path would.
    for (var j = 0u; j < plumes.count.x; j++) {
        if (all(plumes.items[j].emission == vec4<f32>(0.0))) { continue; }
        for (var k = 0u; k < 64u; k++) {
            let at = plumes.items[j].place.w + 4u * k;
            let power = vec3<f32>(bitcast<f32>(plume_light[at]), bitcast<f32>(plume_light[at + 1u]), bitcast<f32>(plume_light[at + 2u]));
            if (all(power <= vec3<f32>(1e-6))) { continue; }
            let block = (vec3<f32>(vec3<u32>(k % 4u, (k / 4u) % 4u, k / 16u)) + 0.5) * plumes.items[j].lattice.xyz / f32(PLUME_BLOCKS);
            let delta = plume_place(j, block) - p;
            let size = bitcast<f32>(plume_light[at + 3u]);
            let d2 = max(dot(delta, delta), 0.2 * size * size);
            let d = sqrt(d2);
            glow += power / (12.566 * d2) * exp(-0.35 * plume_depth(p, delta / d, d, 3.0, 0.5));
        }
    }
    let to = plumes.items[i].place.z + 2u * id.x;
    plume_light[to] = u32(sun * 65535.0 + 0.5) | (u32(min(sky, 1.0) * 65535.0 + 0.5) << 16u);
    plume_light[to + 1u] = plume_pack(glow);
}
