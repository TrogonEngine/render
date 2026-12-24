// Light traced from the sun and the lamps through glass and off polished
// metal until it lands on another surface: photon splatting with a fixed
// budget (after McGuire and Luebke 2009, Hardware-Accelerated Global
// Illumination by Image Space Photon Mapping). Each photon aims at one
// caster's bounding sphere. Pairs of a light and a caster share the budget.
// rt_out is the memory of caustics_data.wgsl, rt_lights all lights.
#include "rt.wgsl"
#include "spectral.wgsl"
#include "reference_glass.wgsl"
#include "path_bsdf.wgsl"
#include "caustics_data.wgsl"

const CAUSTIC_FACES: u32 = 10u;
// Rougher metal spreads its light too far to be worth photons.
const CAUSTIC_ROUGH: f32 = 0.35;

fn caustic_word(i: u32) -> u32 { return rt_out[i]; }
// Area lights cast no caustics, so the table is not needed.
fn path_ltc(i: u32) -> u32 { return 0u; }

@compute @workgroup_size(64)
fn cs_photons(@builtin(global_invocation_id) id: vec3<u32>, @builtin(workgroup_id) group: vec3<u32>) {
    if (id.x >= caustic_word(7u)) { return; }
    let slot = CAUSTIC_PHOTONS + 8u * id.x;
    rt_out[slot + 7u] = 0u; // no radius: nothing landed
    // Pairs own whole workgroups, in order.
    var low = 0u;
    var high = caustic_word(8u);
    while (high - low > 1u) {
        let mid = (low + high) / 2u;
        if (caustic_word(CAUSTIC_PAIRS + 8u * mid) <= id.x) { low = mid; } else { high = mid; }
    }
    let pair = CAUSTIC_PAIRS + 8u * low;
    let count = caustic_word(pair + 1u);
    let k = caustic_word(pair + 2u);
    let caster = caustic_word(pair + 3u);
    let sphere = caustic_row(pair + 4u);
    // One sequence runs on over the frames (Roberts 2018), so that together
    // they cover the sphere ever more evenly.
    let index = id.x - caustic_word(pair) + (caustic_word(4u) & 1023u) * count;
    let shift = hash2(vec2<u32>(k, caster), 5u);
    let u = fract(shift + vec2<f32>(f32((index * 3242174889u) >> 8u), f32((index * 2447445414u) >> 8u)) / 16777216.0);
    let r0 = hash2(vec2<u32>(id.x, caustic_word(4u)), 11u);

    var o: vec3<f32>;
    var d: vec3<f32>;
    var light: vec3<f32>;
    var spread: f32; // splat radius, or for a lamp per metre
    let sun = k == 0xffffffffu;
    if (sun) {
        let l = path_sunward();
        d = -cone_dir(l, frame.soft.x * 0.5, r0);
        let t = normalize(cross(l, select(vec3<f32>(0.0, 1.0, 0.0), vec3<f32>(1.0, 0.0, 0.0), abs(l.y) > 0.9)));
        let q = sqrt(u.x) * sphere.w;
        o = sphere.xyz + (t * cos(6.2831853 * u.y) + cross(l, t) * sin(6.2831853 * u.y)) * q - d * (sphere.w * 1.01 + 0.001);
        light = frame.sun_color.rgb * (3.14159265 * sphere.w * sphere.w / f32(count));
        light *= ref_visibility(o, -d, RT_FAR, 0.0, vec3<f32>(0.0)) * cloud_visibility(o);
        spread = sphere.w * sqrt(3.14159265 / f32(count));
    } else {
        o = path_light_point(k, sphere.xyz, r0);
        let to = sphere.xyz - o;
        let away = length(to);
        // The cone that holds the sphere, or all directions from inside it.
        var least = -1.0;
        if (away > sphere.w * 1.0001) { least = sqrt(1.0 - (sphere.w * sphere.w) / (away * away)); }
        let axis = to / max(away, 0.0001);
        // 1 - cosine keeps its precision for a small sphere far away.
        let lift = u.x * (1.0 - least);
        let side = sqrt(max(0.0, lift * (2.0 - lift)));
        let t = normalize(cross(axis, select(vec3<f32>(0.0, 1.0, 0.0), vec3<f32>(1.0, 0.0, 0.0), abs(axis.y) > 0.9)));
        d = normalize(axis * (1.0 - lift) + (t * cos(6.2831853 * u.y) + cross(axis, t) * sin(6.2831853 * u.y)) * side);
        let angle = 6.2831853 * (1.0 - least) / f32(count);
        light = rt_lights[k].color_shadow.rgb * (angle * beam_attenuation(rt_lights[k], -d));
        if (rt_lights[k].direction_type.w > 0.5) {
            let spot = clamp((dot(d, rt_lights[k].direction_type.xyz) - rt_lights[k].cone.x) * rt_lights[k].cone.y, 0.0, 1.0);
            light *= spot * spot;
        }
        spread = sqrt(angle);
    }
    if (all(light <= vec3<f32>(0.0))) { return; }

    var basis = vec3<f32>(0.0);
    var nm = 0.0;
    var media: array<u32, 4>;
    var depth = 0u;
    var travelled = 0.0;
    var bent = false;
    var shells = 0u;
    for (var step = 0u; step < CAUSTIC_FACES; step++) {
        let medium = media[depth];
        let h = ref_hit(o, d, vec2<u32>(id.x, caustic_word(4u)), 97u * step, medium);
        if (!h.hit) { return; }
        travelled += h.t;
        if (!bent && ref_shadowless(h)) { // such as the bulb around a lamp
            o += d * past_hit(h.t);
            shells++;
            continue;
        }
        if (step == shells && h.inst != caster) { return; }
        let pos = o + d * h.t;
        var n = hit_normal(h);
        let front = dot(n, d) < 0.0;
        if (!front) { n = -n; }
        let m = rt_instances[h.inst];
        let mr = ray_map(h, 9u, 2u);
        let g = ref_glass(h);
        if (medium != 0u) { light *= ref_absorption(medium, h.t, basis); }
        let bias = max(0.00003, 0.000002 * h.t);
        let r = hash2(vec2<u32>(id.x, caustic_word(4u)), 97u * step + 31u);
        if (g != 0u) {
            let thickness = ref_value(g + 2u);
            let sheet = thickness >= 0.0;
            let entering = front || sheet;
            // What a body does not transmit it scatters: that ends here.
            if (entering && r.x >= ref_transmission(g, mr)) { return; }
            if (caustic_word(14u) != 0u && nm == 0.0 && !sheet && ref_value(g + 1u) > 0.0) {
                let band = (id.x + caustic_word(4u)) & 15u;
                let at = 400.0 + 20.0 * f32(band);
                nm = mix(max(400.0, at - 10.0), min(700.0, at + 10.0), fract(r.x * 61.0));
                basis = spectral_basis(band);
                light = dot(light, basis) * spectral_response(band);
            }
            var incident = ref_ior(medium, nm);
            var beyond = ref_ior(g, nm);
            if (!entering) {
                if (depth == 0u) { incident = beyond; light *= ref_absorption(g, h.t, basis); }
                beyond = ref_ior(media[max(1u, depth) - 1u], nm);
            }
            let eta = incident / beyond;
            let c = clamp(-dot(n, d), 0.0, 1.0);
            let f = ref_fresnel(c, eta, sheet);
            if (r.y < f.x) {
                d = reflected_direction(d, n);
                o = pos + n * bias;
            } else {
                let through = normalize(eta * d + (eta * c - f.y) * n);
                if (entering) {
                    light *= ref_spectrum(clamp(m.albedo.rgb * surface_color(h).rgb * ray_map(h, 7u, 1u), vec3<f32>(0.0), vec3<f32>(1.0)), basis);
                }
                if (sheet) {
                    let path = thickness / max(f.y, 0.00001);
                    light *= ref_absorption(g, path, basis);
                    o = pos + through * path - n * bias;
                } else {
                    if (entering && depth < 3u) { depth++; media[depth] = g; }
                    else if (!entering && depth > 0u) { depth--; }
                    d = through;
                    o = pos - n * bias;
                }
            }
            bent = true;
            continue;
        }
        let metal = clamp(m.emission.w * mr.b, 0.0, 1.0);
        let rough = clamp(m.albedo.w * mr.g, 0.045, 1.0);
        if (metal > 0.5 && rough < CAUSTIC_ROUGH) {
            let tint = clamp(m.albedo.rgb * surface_color(h).rgb, vec3<f32>(0.0), vec3<f32>(1.0));
            let next = path_bounce(path_lobes(n, -d, vec3<f32>(0.0), tint, rough), 0.0, r);
            if (all(next.weight <= vec3<f32>(0.0))) { return; }
            light *= ref_spectrum(next.weight, basis);
            d = next.dir;
            o = pos + n * bias;
            bent = true;
            continue;
        }
        // Light that arrives straight is the lamps' own shading.
        if (!bent) { return; }
        if (sun) { spread = spread * 1.6; }
        else {
            // The lamp's range counts along the whole path.
            let f = travelled * travelled / (rt_lights[k].position_range.w * rt_lights[k].position_range.w);
            if (f >= 1.0) { return; }
            light *= (1.0 - f * f) * (1.0 - f * f);
            spread = spread * travelled * 1.6;
        }
        rt_out[slot] = bitcast<u32>(pos.x);
        rt_out[slot + 1u] = bitcast<u32>(pos.y);
        rt_out[slot + 2u] = bitcast<u32>(pos.z);
        rt_out[slot + 3u] = bitcast<u32>(light.r);
        rt_out[slot + 4u] = bitcast<u32>(light.g);
        rt_out[slot + 5u] = bitcast<u32>(light.b);
        rt_out[slot + 6u] = caustic_encode_normal(n);
        rt_out[slot + 7u] = bitcast<u32>(spread);
        return;
    }
}
