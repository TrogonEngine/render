// Traced lighting, first stage: for each pixel, light that reaches its
// surface directly, and one path of indirect light (or, in front of glass,
// one path from the eye). path_filter.wgsl accumulates and smooths the
// result, path_resolve.wgsl adds it to the picture. rt_out is the memory of
// path_data.wgsl here, rt_previous_hdr the surface buffer, rt_lights all
// lights of the packet, and rt_irradiance the filtered environment: a path
// that leaves the scene needs radiance.
#include "rt.wgsl"
#include "spectral.wgsl"
#include "reference_glass.wgsl"
#include "surface_buffer.wgsl"
#include "path_data.wgsl"
#include "path_bsdf.wgsl"
#include "path_reservoir.wgsl"

// Glass faces a path may cross besides its bounces.
const PATH_FACES: u32 = 8u;

fn path_word(i: u32) -> u32 { return rt_out[i]; }
fn path_ltc(i: u32) -> u32 { return rt_out[PATH_LTC + i]; }

// A sequence that fills the unit cube evenly over frames, shifted for each
// pixel and use (Roberts 2018, The Unreasonable Effectiveness of
// Quasirandom Sequences). Values that decide together must come from one
// call: two calls advance in step.
fn path_even(px: vec2<u32>, k: u32) -> vec3<f32> {
    let turn = path_turn();
    let use_id = k + (turn >> 10u) * 7919u;
    let shift = vec3<f32>(hash2(px, use_id), hash2(px, use_id + 1u).x);
    return fract(shift + f32(turn & 1023u) * vec3<f32>(0.819172513, 0.671043607, 0.549700478));
}

fn path_sky(d: vec3<f32>) -> vec3<f32> {
    return textureSampleLevel(rt_irradiance, rt_sampler, d, 0, 0.0).rgb * frame.env.x;
}

// Whether a light's way from p crosses glass that focuses it. Its caustics
// then bring what a tinted straight shadow would.
fn path_focused(p: vec3<f32>, d: vec3<f32>, reach: f32) -> bool {
    var distance = 0.0;
    for (var layer = 0u; layer < 24u && distance < reach; layer++) {
        let h = raw_trace(p + d * distance, d, reach - distance, false);
        if (!h.hit) { return false; }
        for (var i = 0u; i < path_word(36u); i++) {
            if (path_word(72u + i) == h.inst) { return true; }
        }
        distance = past_hit(distance + h.t);
    }
    return false;
}

fn path_focuses(k: u32) -> bool {
    if (!path_flag(PATH_CAUSTICS)) { return false; }
    for (var i = 0u; i < path_word(38u); i++) {
        if (path_word(40u + i) == k) { return true; }
    }
    return false;
}

// Sunlight's shadow at p, tinted by glass in its way.
fn path_sun_visibility(p: vec3<f32>, u: vec2<f32>, nm: f32, basis: vec3<f32>) -> vec3<f32> {
    let l = cone_dir(path_sunward(), frame.soft.x * 0.5, u);
    if (path_flag(PATH_CAUSTICS) && path_word(37u) != 0u && path_focused(p, l, RT_FAR)) { return vec3<f32>(0.0); }
    return ref_visibility(p, l, RT_FAR, nm, basis) * cloud_visibility(p);
}

fn path_light_visibility(k: u32, p: vec3<f32>, u: vec2<f32>, nm: f32, basis: vec3<f32>) -> vec3<f32> {
    if (rt_lights[k].color_shadow.w < 0.0) { return vec3<f32>(1.0); }
    let beam = path_light_point(k, p, u) - p;
    let extent = length(beam);
    if (extent <= 0.002) { return vec3<f32>(1.0); }
    if (path_focuses(k) && path_focused(p, beam / extent, extent - 0.001)) { return vec3<f32>(0.0); }
    return ref_visibility(p, beam / extent, extent - 0.001, nm, basis);
}

// Direct light at a hit away from the eye, both lobes: the sun or one local
// light, whichever chance picks by what they would bring. One shadow ray a
// surface keeps the cost of a bounce down.
fn path_direct(s: PathLobes, p: vec3<f32>, px: vec2<u32>, seed: u32, nm: f32, basis: vec3<f32>) -> vec3<f32> {
    let day = path_reflect(s, path_sunward(), frame.sun_color.rgb);
    var c = s.diffuse * day.diffuse + day.specular;
    let u = path_random(px, seed + 3u);
    var dir = cone_dir(path_sunward(), frame.soft.x * 0.5, u);
    var reach = RT_FAR;
    let pick = path_candidates(s, p, px, seed, 4u);
    let sun = path_luma(c);
    if (pick.weight > 0.0) {
        let l = path_local(pick.light, p, s);
        let lamp = (s.diffuse * l.diffuse + l.specular) * pick.weight;
        let worth = path_luma(lamp);
        let chance = worth / max(worth + sun, 1e-12);
        if (path_random(px, seed + 5u).x < chance) {
            c = lamp / chance;
            reach = 0.0;
            if (rt_lights[pick.light].color_shadow.w >= 0.0) {
                let beam = path_light_point(pick.light, p, pick.point) - p;
                let extent = length(beam);
                if (extent > 0.002) {
                    dir = beam / extent;
                    reach = extent - 0.001;
                }
            }
        } else {
            c /= 1.0 - chance;
        }
    }
    if (all(c <= vec3<f32>(0.0))) { return c; }
    c = ref_spectrum(c, basis);
    if (reach >= RT_FAR) { c *= cloud_visibility(p); }
    if (reach > 0.0) { c *= ref_visibility(p, dir, reach, nm, basis); }
    return c;
}

struct PathResult {
    light: vec3<f32>,
    distance: f32, // to the first hit
    normal: vec3<f32>,
};

// The light that arrives at o from direction d. One loop follows glass and
// opaque surfaces alike, so each kind of ray has a single call site.
fn path_arriving(start: vec3<f32>, first: vec3<f32>, px: vec2<u32>, bounces: u32) -> PathResult {
    var out = PathResult(vec3<f32>(0.0), RT_FAR, -first);
    var o = start;
    var d = first;
    var beta = vec3<f32>(1.0);
    var basis = vec3<f32>(0.0);
    var nm = 0.0;
    var media: array<u32, 6>;
    var depth = 0u;
    var left = bounces;
    for (var step = 0u; step < bounces + PATH_FACES; step++) {
        let seed = 64u + 256u * step;
        let medium = media[depth];
        let h = ref_hit(o, d, px, path_turn() * 1009u + seed, medium);
        if (!h.hit) {
            out.light += beta * ref_spectrum(path_sky(d), basis);
            break;
        }
        let pos = o + d * h.t;
        var n = hit_normal(h);
        let front = dot(n, d) < 0.0;
        if (!front) { n = -n; }
        if (step == 0u) {
            out.distance = h.t;
            out.normal = n;
        }
        let m = rt_instances[h.inst];
        let mr = ray_map(h, 9u, 2u);
        let albedo = clamp(m.albedo.rgb * surface_color(h).rgb * ray_map(h, 7u, 1u), vec3<f32>(0.0), vec3<f32>(1.0));
        let g = ref_glass(h);
        if (medium != 0u) { beta *= ref_absorption(medium, h.t, basis); }
        out.light += beta * ref_spectrum(m.emission.rgb * ray_map(h, 8u, 16u), basis);
        if (g != 0u) {
            let thickness = ref_value(g + 2u);
            let sheet = thickness >= 0.0;
            let entering = front || sheet;
            var event = path_random(px, seed + 11u);
            if (step == 0u) { event = path_even(px, 1201u).xy; }
            if (!entering || event.x < ref_transmission(g, mr)) {
                if (path_flag(PATH_DISPERSION) && nm == 0.0 && !sheet && ref_value(g + 1u) > 0.0) {
                    // From here on the path carries one wavelength. The
                    // bands' responses add up to white over 16 frames.
                    let band = (path_turn() * 7u + u32(hash2(px, 977u).x * 16.0)) % 16u;
                    let at = 400.0 + 20.0 * f32(band);
                    nm = mix(max(400.0, at - 10.0), min(700.0, at + 10.0), path_random(px, seed + 19u).x);
                    basis = spectral_basis(band);
                    beta = dot(beta, basis) * spectral_response(band);
                }
                var incident = ref_ior(medium, nm);
                var target_ior = ref_ior(g, nm);
                if (!entering) {
                    // The path may have started inside a closed volume.
                    if (depth == 0u) { incident = target_ior; beta *= ref_absorption(g, h.t, basis); }
                    target_ior = ref_ior(media[max(1u, depth) - 1u], nm);
                }
                let eta = incident / target_ior;
                let c = clamp(-dot(n, d), 0.0, 1.0);
                let f = ref_fresnel(c, eta, sheet);
                let bias = max(0.00003, 0.000002 * h.t);
                if (event.y < f.x) {
                    d = reflected_direction(d, n);
                    o = pos + n * bias;
                } else {
                    let through = normalize(eta * d + (eta * c - f.y) * n);
                    if (entering) { beta *= ref_spectrum(albedo, basis); }
                    if (sheet) {
                        let path = thickness / max(f.y, 0.00001);
                        beta *= ref_absorption(g, path, basis);
                        o = pos + through * path - n * bias;
                    } else {
                        // Radiance grows as it enters a denser medium.
                        beta *= eta * eta;
                        if (entering && depth < 5u) { depth++; media[depth] = g; }
                        else if (!entering && depth > 0u) { depth--; }
                        d = through;
                        o = pos - n * bias;
                    }
                }
                continue;
            }
        }
        let metal = clamp(m.emission.w * mr.b, 0.0, 1.0);
        let s = path_lobes(n, -d, albedo * (1.0 - metal), mix(vec3<f32>(0.04), albedo, metal), clamp(m.albedo.w * mr.g, 0.045, 1.0));
        o = pos + n * max(0.0003, 0.00002 * h.t);
        out.light += beta * path_direct(s, o, px, seed + 23u, nm, basis);
        if (left <= 1u) { break; }
        left--;
        let next = path_bounce(s, path_random(px, seed + 41u).x, path_random(px, seed + 43u));
        beta *= ref_spectrum(next.weight, basis);
        d = next.dir;
        let most = max(abs(beta.r), max(abs(beta.g), abs(beta.b)));
        if (most < 0.0005) { break; }
        // End paths that carry little by chance, once two bounces deep.
        if (left + 1u < bounces) {
            let keep = clamp(most, 0.05, 1.0);
            if (path_random(px, seed + 47u).x >= keep) { break; }
            beta /= keep;
        }
    }
    return out;
}

// Bounds rare bright samples relative to what the picture can show.
fn path_bound(c: vec3<f32>) -> vec3<f32> {
    let limit = 64.0 / max(frame.env.y, 0.0001);
    let peak = max(abs(c.r), max(abs(c.g), abs(c.b)));
    return select(c, c * (limit / peak), peak > limit);
}

fn path_store(i: u32, l: PathLight) {
    let w = path_encode(l);
    rt_out[i] = w.x;
    rt_out[i + 1u] = w.y;
    rt_out[i + 2u] = w.z;
    rt_out[i + 3u] = w.w;
}

fn path_keep_surface(px: vec2<i32>, z: f32, n: vec3<f32>, material: u32) {
    let at = path_at(path_surfaces(false), 3u, px);
    rt_out[at] = bitcast<u32>(z);
    rt_out[at + 1u] = path_encode_normal(n);
    rt_out[at + 2u] = material;
}

// The surface a pixel shows, as both stages start from it.
struct PathStart {
    lobes: PathLobes,
    p: vec3<f32>,
    z: f32,
    kind: u32,
};

fn path_start(px: vec2<i32>) -> PathStart {
    let texel = surface_unpack(textureLoad(rt_previous_hdr, px, 0));
    let depth = textureLoad(rt_depth, px, 0);
    let ray = path_ray(vec2<f32>(px), false);
    let v = -normalize(ray);
    var n = texel.normal;
    // A normal map can turn away from the eye, where no lobe is defined.
    let facing = dot(n, v);
    if (facing < 0.02) { n = normalize(n + v * (0.02 - facing)); }
    let s = path_lobes(n, v, texel.albedo * (1.0 - texel.metal), mix(vec3<f32>(0.04), texel.albedo, texel.metal), max(texel.rough, 0.045));
    if (depth <= 0.0) { return PathStart(s, vec3<f32>(0.0), 0.0, 0u); }
    let z = -view_pos(px).z;
    // Leave the surface towards the eye as well: at the foot of a wall the
    // normal alone can keep the start on the other face.
    let p = path_eye(false) + ray * z + (n + v) * (0.0004 * z + 0.0005);
    return PathStart(s, p, z, select(0u, PATH_OPAQUE, texel.valid));
}

// First the surfaces, and the light that reaches them directly.
@compute @workgroup_size(8, 8)
fn cs_direct(@builtin(global_invocation_id) id: vec3<u32>) {
    let px = vec2<i32>(id.xy);
    if (any(px >= path_size())) { return; }
    var out = PathLight(vec3<f32>(0.0), vec3<f32>(0.0), vec2<f32>(0.0));
    path_forget(px);
    let start = path_start(px);
    if (path_flag(PATH_FULL) && rt_coverage[0] != 0u) {
        // Glass in front of what the depth holds: the pixel shows it.
        let ray = path_ray(vec2<f32>(px), false);
        let away = length(ray);
        if (path_glass_ahead(path_eye(false), ray / away, select(RT_FAR, start.z * away * 0.9999, start.z > 0.0))) {
            path_keep_surface(px, 0.0001, vec3<f32>(0.0, 0.0, 1.0), path_encode_material(0.0, 1.0, 0.0, PATH_GLASS));
            path_store(path_at(PATH_A, 4u, px), out);
            return;
        }
    }
    if (start.kind == 0u) {
        path_keep_surface(px, 0.0, vec3<f32>(0.0, 0.0, 1.0), 0u);
        path_store(path_at(PATH_A, 4u, px), out);
        return;
    }
    let s = start.lobes;
    path_keep_surface(px, start.z, s.n, path_encode_material(path_luma(s.diffuse), path_luma(s.f0), s.rough, PATH_OPAQUE));
    let sun = path_reflect(s, path_sunward(), frame.sun_color.rgb);
    if (any(s.diffuse * sun.diffuse + sun.specular > vec3<f32>(0.0))) {
        let vis = path_sun_visibility(start.p, path_even(id.xy, 71u).xy, 0.0, vec3<f32>(0.0));
        out.diffuse += sun.diffuse * vis;
        out.specular += sun.specular * vis;
    }
    let picked = path_resample(s, start.p, px, start.z);
    if (picked.weight > 0.0) {
        let l = path_local(picked.light, start.p, s);
        // The reservoir knows that the light is visible. Glass still tints it.
        var tint = vec3<f32>(picked.weight);
        if (rt_coverage[0] != 0u) { tint *= path_light_visibility(picked.light, start.p, picked.point, 0.0, vec3<f32>(0.0)); }
        out.diffuse += l.diffuse * tint;
        out.specular += l.specular * tint;
    }
    out.specular /= s.gloss;
    path_store(path_at(PATH_A, 4u, px), out);
}

// Then the light that arrives after at least one more surface. A stage of
// its own keeps fewer values alive than one shader for everything.
@compute @workgroup_size(8, 8)
fn cs_path(@builtin(global_invocation_id) id: vec3<u32>) {
    let px = vec2<i32>(id.xy);
    if (any(px >= path_size())) { return; }
    let kind = path_word(path_at(path_surfaces(false), 3u, px) + 2u) >> 24u;
    if (kind == 0u) { return; }
    let at = path_at(PATH_A, 4u, px);
    var out = path_light(at);
    var o = path_eye(false);
    let ray = path_ray(vec2<f32>(px), false);
    var next = PathBounce(normalize(ray), vec3<f32>(1.0), true);
    var bounces = path_word(9u) + 1u;
    var body = vec3<f32>(1.0);
    var gloss = vec3<f32>(1.0);
    if (kind == PATH_OPAQUE) {
        let start = path_start(px);
        o = start.p;
        body = max(start.lobes.diffuse, vec3<f32>(0.0001));
        gloss = start.lobes.gloss;
        let u = path_even(id.xy, 73u);
        next = path_bounce(start.lobes, u.z, u.xy);
        bounces -= 1u;
    }
    if (all(next.weight <= vec3<f32>(0.0))) { return; }
    let r = path_arriving(o, next.dir, id.xy, bounces);
    if (kind == PATH_GLASS) {
        path_keep_surface(px, max(r.distance / length(ray), 0.0001), r.normal, path_encode_material(0.0, 1.0, 0.0, PATH_GLASS));
    }
    if (next.gloss) {
        out.specular += path_bound(r.light * next.weight) / gloss;
        out.extra.x = min(r.distance, 60000.0);
    } else {
        // Carry the light on a white surface: its colour is applied at full
        // resolution after smoothing.
        out.diffuse += path_bound(r.light * next.weight / body);
    }
    path_store(at, out);
}
