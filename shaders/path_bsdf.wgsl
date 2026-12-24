// The raster materials' diffuse and GGX lobes for traced paths, and their
// light from one entry of rt_lights. Units follow the raster passes: a
// light's colour is what a white diffuse surface facing it reflects.
// Includers define path_ltc, which reads a word of the area light table.

#include "path_gloss.wgsl"

struct PathLobes {
    n: vec3<f32>,
    v: vec3<f32>,
    diffuse: vec3<f32>,
    f0: vec3<f32>,
    rough: f32,
    nv: f32,
    gain: vec3<f32>,  // of light that hits a second microfacet
    gloss: vec3<f32>, // the share of white surroundings the GGX lobe reflects
};

// Light reflected by a white diffuse lobe, and by the GGX lobe.
struct PathReflected {
    diffuse: vec3<f32>,
    specular: vec3<f32>,
};

fn path_lobes(n: vec3<f32>, v: vec3<f32>, diffuse: vec3<f32>, f0: vec3<f32>, rough: f32) -> PathLobes {
    let nv = max(dot(n, v), 0.0001);
    let gain = path_gain(f0, path_split_sum(rough, nv));
    let gloss = path_gloss(f0, rough, nv);
    return PathLobes(n, v, diffuse, f0, rough, nv, gain, gloss);
}

fn path_fresnel(f0: vec3<f32>, vh: f32) -> vec3<f32> {
    let k = 1.0 - clamp(vh, 0.0, 1.0);
    let k2 = k * k;
    return f0 + (vec3<f32>(1.0) - f0) * (k2 * k2 * k);
}

// Height-correlated Smith masking and shadowing over 4 nl nv.
fn path_smith(nv: f32, nl: f32, a: f32) -> f32 {
    let a2 = a * a;
    return 0.5 / max(nl * sqrt(nv * nv * (1.0 - a2) + a2) + nv * sqrt(nl * nl * (1.0 - a2) + a2), 0.00001);
}

// Light of the given colour from direction l.
fn path_reflect(s: PathLobes, l: vec3<f32>, radiance: vec3<f32>) -> PathReflected {
    let nl = dot(s.n, l);
    if (nl <= 0.0) { return PathReflected(vec3<f32>(0.0), vec3<f32>(0.0)); }
    let h = normalize(s.v + l);
    let nh = max(dot(s.n, h), 0.0);
    let a = s.rough * s.rough;
    let f = path_fresnel(s.f0, dot(s.v, h));
    let q = nh * nh * (a * a - 1.0) + 1.0;
    // The 1/pi of the distribution cancels the pi of the light's unit.
    let d = a * a / (q * q);
    return PathReflected((vec3<f32>(1.0) - f) * radiance * nl, d * path_smith(s.nv, nl, a) * f * (vec3<f32>(1.0) + s.gain) * radiance * nl);
}


// A bilinear lookup without copying whole cells around.
fn path_ltc_term(c: vec2<u32>, e: vec2<u32>, f: vec2<f32>, k: u32) -> vec2<f32> {
    let a = unpack2x16float(path_ltc((c.y * 64u + c.x) * 3u + k));
    let b = unpack2x16float(path_ltc((c.y * 64u + e.x) * 3u + k));
    let d = unpack2x16float(path_ltc((e.y * 64u + c.x) * 3u + k));
    let g = unpack2x16float(path_ltc((e.y * 64u + e.x) * 3u + k));
    return mix(mix(a, b, f.x), mix(d, g, f.x), f.y);
}

// Local light k at p, without its shadow. The same falloff, cone, profile
// and area terms as the raster lights.
fn path_local(k: u32, p: vec3<f32>, s: PathLobes) -> PathReflected {
    let none = PathReflected(vec3<f32>(0.0), vec3<f32>(0.0));
    let at = rt_lights[k].position_range;
    let shape = rt_lights[k].direction_type;
    let color = rt_lights[k].color_shadow.rgb;
    let kind = u32(shape.w + 0.5);
    let delta = at.xyz - p;
    let d2 = max(dot(delta, delta), 0.0001);
    if (kind < 2u) {
        let f = d2 / (at.w * at.w);
        if (f >= 1.0) { return none; }
        let dir = delta * inverseSqrt(d2);
        var fade = (1.0 - f * f) * (1.0 - f * f) / d2;
        if (kind == 1u) {
            let cone = rt_lights[k].cone.xy;
            let spot = clamp((dot(-dir, shape.xyz) - cone.x) * cone.y, 0.0, 1.0);
            fade *= spot * spot;
        }
        if (fade <= 0.0 || dot(s.n, dir) <= 0.0) { return none; }
        return path_reflect(s, dir, color * (fade * beam_attenuation(rt_lights[k], dir)));
    }
    let front = dot(delta, shape.xyz) < 0.0;
    if (!front && (kind & 1u) == 0u) { return none; }
    let side = rt_lights[k].cone;
    let up = cross(shape.xyz, normalize(side.xyz)) * side.w;
    var uv = vec2<f32>(dot(-delta, side.xyz), dot(-delta, up)) / vec2<f32>(dot(side.xyz, side.xyz), side.w * side.w);
    if (kind >= 4u) { uv /= max(length(uv), 1.0); } else { uv = clamp(uv, vec2<f32>(-1.0), vec2<f32>(1.0)); }
    let off = delta + side.xyz * uv.x + up * uv.y;
    let f = dot(off, off) / (at.w * at.w);
    if (f >= 1.0) { return none; }
    let fade = (1.0 - f * f) * (1.0 - f * f);
    let polygon = area_shape(-delta, side.xyz, up, kind, s.n, s.v);
    let plain = mat3x3<f32>(vec3<f32>(1.0, 0.0, 0.0), vec3<f32>(0.0, 1.0, 0.0), vec3<f32>(0.0, 0.0, 1.0));
    let cell = clamp(vec2<f32>(s.rough, sqrt(1.0 - min(s.nv, 1.0))), vec2<f32>(0.0), vec2<f32>(1.0)) * 63.0;
    let c = vec2<u32>(floor(cell));
    let e = min(c + vec2<u32>(1u), vec2<u32>(63u));
    let part = fract(cell);
    let m0 = path_ltc_term(c, e, part, 0u);
    let m1 = path_ltc_term(c, e, part, 1u);
    let lobe = path_ltc_term(c, e, part, 2u);
    let inverse = mat3x3<f32>(vec3<f32>(m0.x, 0.0, m0.y), vec3<f32>(0.0, 1.0, 0.0), vec3<f32>(m1.x, 0.0, m1.y));
    let gloss = area_form_factor(inverse, polygon, front) * (s.f0 * lobe.x + (vec3<f32>(1.0) - s.f0) * lobe.y) * (vec3<f32>(1.0) + s.gain);
    return PathReflected(color * (fade * area_form_factor(plain, polygon, front)), color * fade * gloss);
}

// The point of light k that a shadow ray aims at: somewhere on an area
// light, or on the disc that a round light shows to p.
fn path_light_point(k: u32, p: vec3<f32>, u: vec2<f32>) -> vec3<f32> {
    let at = rt_lights[k].position_range.xyz;
    let shape = rt_lights[k].direction_type;
    let kind = u32(shape.w + 0.5);
    if (kind >= 2u) {
        let side = rt_lights[k].cone;
        let up = cross(shape.xyz, normalize(side.xyz)) * side.w;
        var q = 2.0 * u - 1.0;
        if (kind >= 4u) { q = sqrt(u.x) * vec2<f32>(cos(6.2831853 * u.y), sin(6.2831853 * u.y)); }
        return at + side.xyz * q.x + up * q.y;
    }
    // These records keep the source's radius where the raster lights keep
    // their shadow map's index: both are negative for a light without shadow.
    let radius = rt_lights[k].color_shadow.w;
    let to = at - p;
    let d2 = dot(to, to);
    if (radius <= 0.0 || d2 <= 0.0001) { return at; }
    let dir = to * inverseSqrt(d2);
    let t = normalize(cross(dir, select(vec3<f32>(0.0, 1.0, 0.0), vec3<f32>(1.0, 0.0, 0.0), abs(dir.y) > 0.9)));
    let r = sqrt(u.x) * min(radius, 0.5 * sqrt(d2));
    return at + (t * cos(6.2831853 * u.y) + cross(dir, t) * sin(6.2831853 * u.y)) * r;
}

// Towards the sun, or zero without one: then no lobe faces it.
fn path_sunward() -> vec3<f32> {
    let d = -frame.sun_dir.xyz;
    return d * inverseSqrt(max(dot(d, d), 1e-12));
}

struct PathBounce {
    dir: vec3<f32>,
    weight: vec3<f32>, // what the path keeps, the lobe's choice included
    gloss: bool,
};

fn path_cosine(n: vec3<f32>, u: vec2<f32>) -> vec3<f32> {
    let angle = 6.2831853 * u.x;
    let t = normalize(cross(n, select(vec3<f32>(0.0, 1.0, 0.0), vec3<f32>(1.0, 0.0, 0.0), abs(n.y) > 0.9)));
    return normalize(sqrt(u.y) * (cos(angle) * t + sin(angle) * cross(n, t)) + sqrt(1.0 - u.y) * n);
}

// How often a path follows the GGX lobe rather than the diffuse one.
fn path_gloss_chance(s: PathLobes) -> f32 {
    let d = path_luma(abs(s.diffuse));
    let g = path_luma(abs(s.gloss));
    if (d <= 0.0005) { return 1.0; }
    return clamp(g / (g + d), 0.2, 0.9);
}

// Picks where a path goes next. Weight is zero below the surface.
fn path_bounce(s: PathLobes, pick: f32, u: vec2<f32>) -> PathBounce {
    let chance = path_gloss_chance(s);
    let a = s.rough * s.rough;
    if (pick < chance) {
        // Sample the normals the eye sees (Heitz 2018): the weight is then
        // the Fresnel term times the light's own masking.
        let l = visible_gloss(-s.v, s.n, a, u);
        let nl = dot(s.n, l);
        if (nl <= 0.0) { return PathBounce(l, vec3<f32>(0.0), true); }
        let f = path_fresnel(s.f0, dot(s.v, normalize(s.v + l)));
        let g1 = 2.0 * s.nv / (s.nv + sqrt(a * a + (1.0 - a * a) * s.nv * s.nv));
        return PathBounce(l, f * (vec3<f32>(1.0) + s.gain) * (4.0 * s.nv * nl * path_smith(s.nv, nl, a) / (g1 * chance)), true);
    }
    let l = path_cosine(s.n, u);
    let f = path_fresnel(s.f0, dot(s.v, normalize(s.v + l)));
    return PathBounce(l, s.diffuse * (vec3<f32>(1.0) - f) / (1.0 - chance), false);
}
