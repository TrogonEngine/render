// Metallic-roughness BRDF, shadows and lights for the opaque pass.
const PI: f32 = 3.14159265;

fn d_ggx(nh: f32, a: f32) -> f32 {
    let a2 = a * a;
    let d = nh * nh * (a2 - 1.0) + 1.0;
    return a2 / (PI * d * d);
}

// Height-correlated Smith visibility.
fn v_smith(nv: f32, nl: f32, a: f32) -> f32 {
    let a2 = a * a;
    let gv = nl * sqrt(nv * nv * (1.0 - a2) + a2);
    let gl = nv * sqrt(nl * nl * (1.0 - a2) + a2);
    return 0.5 / max(gv + gl, 1e-5);
}

fn f_schlick(f0: vec3<f32>, vh: f32) -> vec3<f32> {
    return f0 + (vec3<f32>(1.0) - f0) * pow(1.0 - vh, 5.0);
}

// Light colours are what a white diffuse surface facing the light
// reflects, so the diffuse term has no 1/pi and the specular term is
// scaled by pi to match.
fn shade(n: vec3<f32>, v: vec3<f32>, l: vec3<f32>, radiance: vec3<f32>, diffuse: vec3<f32>, f0: vec3<f32>, rough: f32) -> vec3<f32> {
    let nl = dot(n, l);
    if (nl <= 0.0) {
        return vec3<f32>(0.0);
    }
    let h = normalize(v + l);
    let nv = max(dot(n, v), 1e-4);
    let nh = max(dot(n, h), 0.0);
    let a = rough * rough;
    let f = f_schlick(f0, max(dot(v, h), 0.0));
    let spec = d_ggx(nh, a) * v_smith(nv, nl, a) * f * PI;
    return (diffuse * (vec3<f32>(1.0) - f) + spec) * radiance * nl;
}

// Soft shadows: percentage-closer soft shadows (Fernando, NVIDIA 2005).
// A blocker search finds the average depth of the casters around the
// receiver; the penumbra grows with the receiver's distance past them,
// and a rotated Vogel disk of comparison taps filters that wide. Taps are
// spun per pixel by interleaved gradient noise; SHADOW_TAPS is the count.
const SHADOW_TAPS: i32 = 12;
const MAX_FILTER_TEXELS: f32 = 10.0;

fn shadow_noise(world: vec3<f32>) -> f32 {
    let p = frame.view_proj * vec4<f32>(world, 1.0);
    let px = (p.xy / p.w * vec2<f32>(0.5, -0.5) + 0.5) * frame.viewport.xy;
    return fract(52.9829189 * fract(dot(floor(px), vec2<f32>(0.06711056, 0.00583715))));
}

fn vogel(i: i32, spin: f32) -> vec2<f32> {
    let r = sqrt((f32(i) + 0.5) / f32(SHADOW_TAPS));
    let a = f32(i) * 2.4 + spin * 6.2831853;
    return vec2<f32>(cos(a), sin(a)) * r;
}

fn in_map(uv: vec2<f32>, depth: f32) -> bool {
    return !(uv.x < 0.0 || uv.y < 0.0 || uv.x > 1.0 || uv.y > 1.0 || depth <= 0.0 || depth > 1.0);
}

// The average depth of the casters within radius texels around uv
// (reverse-Z: a caster is nearer the light, so deeper), and how many.
fn blockers(uv: vec2<f32>, layer: u32, depth: f32, radius: f32, spin: f32) -> vec2<f32> {
    let size = 1.0 / frame.shadow.x;
    var sum = 0.0;
    var n = 0.0;
    for (var i = 0; i < SHADOW_TAPS; i = i + 1) {
        let p = clamp(uv * size + vogel(i, spin) * radius, vec2<f32>(0.0), vec2<f32>(size - 1.0));
        let d = textureLoad(shadow_map, vec2<i32>(p), i32(layer), 0);
        if (d > depth) {
            sum = sum + d;
            n = n + 1.0;
        }
    }
    return vec2<f32>(sum / max(n, 1.0), n);
}

fn shadow_filter(uv: vec2<f32>, layer: u32, depth: f32, radius: f32, spin: f32) -> f32 {
    let t = frame.shadow.x;
    var s = 0.0;
    for (var i = 0; i < SHADOW_TAPS; i = i + 1) {
        s = s + textureSampleCompareLevel(shadow_map, shadow_sampler, uv + vogel(i, spin) * radius * t, i32(layer), depth);
    }
    return s / f32(SHADOW_TAPS);
}

// Reverse-Z shadow maps: the caster nearest the light has the greatest
// depth, so a receiver is lit when its depth, pushed towards the light by
// the bias, is at least the stored one.
fn sun_shadow(world: vec3<f32>, n: vec3<f32>, view_dist: f32) -> f32 {
    if (frame.sun_dir.w < 0.5) {
        return 1.0;
    }
    var c = 0u;
    loop {
        if (c >= frame.counts.y) {
            return 1.0;
        }
        if (view_dist <= frame.cascade_splits[c]) {
            break;
        }
        c = c + 1u;
    }
    let p = frame.cascades[c] * vec4<f32>(world + n * (frame.shadow.z * frame.cascade_texel[c]), 1.0);
    let uv = vec2<f32>(p.x * 0.5 + 0.5, 0.5 - p.y * 0.5);
    let depth = p.z + frame.shadow.y;
    if (!in_map(uv, depth)) {
        return 1.0;
    }
    let spin = shadow_noise(world);
    var radius = 1.0;
    if (frame.soft.x > 0.0) {
        // Casters up to 8 m towards the sun can widen the penumbra.
        let texel = frame.cascade_texel[c];
        let search = clamp(frame.soft.x * 8.0 / texel, 1.5, MAX_FILTER_TEXELS);
        let b = blockers(uv, c, depth, search, spin);
        if (b.y == 0.0) {
            return 1.0;
        }
        let metres = (b.x - depth) * frame.cascade_depth[c];
        radius = clamp(frame.soft.x * metres / texel, 1.0, MAX_FILTER_TEXELS);
    }
    return shadow_filter(uv, c, depth, radius, spin);
}

// The shadow of a point or spot light from shadow slot i.
fn slot_shadow(i: u32, world: vec3<f32>, n: vec3<f32>, dist: f32) -> f32 {
    let p = frame.slots[i] * vec4<f32>(world + n * (frame.shadow.z * 0.02 * dist), 1.0);
    if (p.w <= 0.0) {
        return 1.0;
    }
    let q = p.xyz / p.w;
    let uv = vec2<f32>(q.x * 0.5 + 0.5, 0.5 - q.y * 0.5);
    let depth = q.z + frame.shadow.w;
    let layer = frame.counts.w + i;
    if (!in_map(uv, depth)) {
        return 1.0;
    }
    let sp = frame.slot_params[i];
    let spin = shadow_noise(world);
    var radius = 1.0;
    if (sp.w > 0.0) {
        let dr = p.w;
        let size = 1.0 / frame.shadow.x;
        // uv per metre at distance d is sp.z / d; casters can be anywhere
        // between the light and the receiver, so the search is capped.
        let b = blockers(uv, layer, depth, MAX_FILTER_TEXELS, spin);
        if (b.y == 0.0) {
            return 1.0;
        }
        let db = sp.y / (b.x + sp.x);
        let penumbra = sp.w * max(dr - db, 0.0) / max(db, 1e-3); // metres at the receiver
        radius = clamp(penumbra * sp.z / dr * size, 1.0, MAX_FILTER_TEXELS);
    }
    return shadow_filter(uv, layer, depth, radius, spin);
}

// The slot of a point light's cube face towards world.
fn cube_face(d: vec3<f32>) -> u32 {
    let a = abs(d);
    if (a.x >= a.y && a.x >= a.z) {
        return select(1u, 0u, d.x > 0.0);
    }
    if (a.y >= a.z) {
        return select(3u, 2u, d.y > 0.0);
    }
    return select(5u, 4u, d.z > 0.0);
}

fn point_light(l: Light, world: vec3<f32>, n: vec3<f32>, v: vec3<f32>, diffuse: vec3<f32>, f0: vec3<f32>, rough: f32) -> vec3<f32> {
    let d = l.position_range.xyz - world;
    let dist2 = max(dot(d, d), 1e-4);
    let dir = d * inverseSqrt(dist2);
    let r = l.position_range.w;
    let f = dist2 / (r * r);
    let window = clamp(1.0 - f * f, 0.0, 1.0);
    var atten = window * window / dist2;
    if (l.direction_type.w > 0.5) {
        let cd = dot(-dir, l.direction_type.xyz);
        let s = clamp((cd - l.cone.x) * l.cone.y, 0.0, 1.0);
        atten = atten * s * s;
        if (atten > 0.0 && l.color_shadow.w >= 0.0) {
            atten = atten * slot_shadow(u32(l.color_shadow.w), world, n, sqrt(dist2));
        }
    } else if (atten > 0.0 && l.color_shadow.w >= 0.0) {
        atten = atten * slot_shadow(u32(l.color_shadow.w) + cube_face(world - l.position_range.xyz), world, n, sqrt(dist2));
    }
    if (atten <= 0.0) {
        return vec3<f32>(0.0);
    }
    return shade(n, v, dir, l.color_shadow.rgb * atten, diffuse, f0, rough);
}

// The light cluster of a pixel at a view distance.
fn cluster_of(pos: vec2<f32>, view_dist: f32) -> u32 {
    let g = frame.cluster;
    let tile = min(vec2<u32>(pos * g.xy * frame.viewport.zw), vec2<u32>(g.xy) - vec2<u32>(1u));
    let s = log(max(view_dist, 1e-4)) * frame.cluster_z.x + frame.cluster_z.y;
    let slice = u32(clamp(s, 0.0, g.z - 1.0));
    return (slice * u32(g.y) + tile.y) * u32(g.x) + tile.x;
}

// Box projection (§6 room probes): the reflected ray is intersected with
// the room's box, and the probe is sampled towards the hit point, so
// reflections line up with the room instead of sitting at infinity.
fn box_project(world: vec3<f32>, dir: vec3<f32>, p: Probe) -> vec3<f32> {
    let inv = 1.0 / dir;
    let a = (p.box_max.xyz - world) * inv;
    let b = (p.box_min_layer.xyz - world) * inv;
    let far = max(a, b);
    let t = min(min(far.x, far.y), far.z);
    return world + dir * t - p.center_intensity.xyz;
}

// Four bilinear taps over a 4x4 block: blurs the SSAO noise. Red is the
// ambient occlusion, green the sun's contact shadow.
fn screen_shadows(pos: vec2<f32>) -> vec2<f32> {
    if (frame.env.w < 0.5) {
        return vec2<f32>(1.0);
    }
    // The AO map is a view target: target_uv keeps the taps inside the
    // part the view drew.
    var s = vec2<f32>(0.0);
    s = s + textureSampleLevel(ao_map, clamp_sampler, target_uv(pos + vec2<f32>(-1.0, -1.0)), 0.0).rg;
    s = s + textureSampleLevel(ao_map, clamp_sampler, target_uv(pos + vec2<f32>(1.0, -1.0)), 0.0).rg;
    s = s + textureSampleLevel(ao_map, clamp_sampler, target_uv(pos + vec2<f32>(-1.0, 1.0)), 0.0).rg;
    s = s + textureSampleLevel(ao_map, clamp_sampler, target_uv(pos + vec2<f32>(1.0, 1.0)), 0.0).rg;
    return s * 0.25;
}
