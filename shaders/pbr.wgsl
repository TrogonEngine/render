// Metallic-roughness BRDF, shadows and lights for the opaque pass.
#include "cloud_shadow.wgsl"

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

// Normalized wrap approximates diffuse scattering around a terminator.
// At zero strength the original specular and diffuse terms are unchanged.
fn shade_scatter(n: vec3<f32>, v: vec3<f32>, l: vec3<f32>, radiance: vec3<f32>, diffuse: vec3<f32>, f0: vec3<f32>, rough: f32, scatter: vec4<f32>) -> vec3<f32> {
    let surface = shade(n, v, l, radiance, diffuse, f0, rough);
    if (scatter.w <= 0.0) { return surface; }
    let nl = dot(n, l);
    let wrapped = max(0.0, nl + 0.5) / 2.25;
    let delta = wrapped - max(nl, 0.0);
    let fresnel = f_schlick(f0, sqrt(clamp(0.5 + 0.5 * dot(v,l), 0.0, 1.0)));
    return surface + diffuse * (vec3<f32>(1.0) - fresnel) * radiance * scatter.rgb * delta;
}

// Soft shadows: percentage-closer soft shadows (Fernando, NVIDIA 2005).
// A blocker search finds the average depth of the casters around the
// receiver; the penumbra grows with the receiver's distance past them,
// and a rotated disk of comparison taps filters that wide. Taps are
// spun per pixel by interleaved gradient noise; SHADOW_TAPS is the count.
const SHADOW_TAPS: i32 = 12;
const MAX_FILTER_TEXELS: f32 = 10.0;

// The sine and cosine of the pixel's turn of the disk, which every shadow
// of a fragment shares.
fn shadow_spin(pos: vec2<f32>) -> vec2<f32> {
    let a = fract(52.9829189 * fract(dot(floor(pos), vec2<f32>(0.06711056, 0.00583715)))) * 6.2831853;
    return vec2<f32>(cos(a), sin(a));
}

// Reference views sample a Vogel spiral. The radius grows as
// sqrt((i + 0.5) / SHADOW_TAPS) and the angle advances by 2.4 radians.
const VOGEL = array<vec2<f32>, 12>(
    vec2<f32>(0.2041241, 0.0000000), vec2<f32>(-0.2607080, 0.2388123), vec2<f32>(0.0399376, -0.4546849),
    vec2<f32>(0.3285473, 0.4286296), vec2<f32>(-0.6029957, -0.1067529), vec2<f32>(0.5712918, -0.3632616),
    vec2<f32>(-0.1912204, 0.7107049), vec2<f32>(-0.3641984, -0.7016834), vec2<f32>(0.7904717, 0.2889426),
    vec2<f32>(-0.8225548, 0.3392201), vec2<f32>(0.3967831, -0.8470910), vec2<f32>(0.2926046, 0.9341926));

// Equal-area disk quadrature. Three samples cover the central quarter
// of the area and nine cover the remaining annulus. Each ring has zero
// centroid, so rotating the kernel cannot shift its centre of mass.
// Generate with r * (cos(a), sin(a)): r = .31 at a = 20 + 120*i degrees,
// r = .797 at a = 40*i degrees. The inner radius was fitted to straight
// edge coverage. The outer radius matches the disk's mean squared radius
// of 1/2: sqrt((6 - 3 * .31^2) / 9). Precompute to avoid per-tap trig.
const SHADOW_DISK = array<vec2<f32>, 12>(
    vec2<f32>(0.2913047, 0.1060262),
    vec2<f32>(-0.2374738, 0.1992642),
    vec2<f32>(-0.0538309, -0.3052904),
    vec2<f32>(0.7970000, 0.0000000),
    vec2<f32>(0.6105374, 0.5123017),
    vec2<f32>(0.1383976, 0.7848918),
    vec2<f32>(-0.3985000, 0.6902222),
    vec2<f32>(-0.7489350, 0.2725901),
    vec2<f32>(-0.7489350, -0.2725901),
    vec2<f32>(-0.3985000, -0.6902222),
    vec2<f32>(0.1383976, -0.7848918),
    vec2<f32>(0.6105374, -0.5123017));

// shadow_offset is tap i under a turn, which carries the disk's radius too. With
// the radius applied afterwards, compilers keep the 12 turned taps from one
// shadow to the next, and the shader runs out of registers.
fn shadow_offset(i: i32, turn: vec2<f32>) -> vec2<f32> {
    let t = select(VOGEL[i], SHADOW_DISK[i], game_filters());
    return vec2<f32>(t.x * turn.x - t.y * turn.y, t.y * turn.x + t.x * turn.y);
}

fn in_map(uv: vec2<f32>, depth: f32) -> bool {
    return !(uv.x < 0.0 || uv.y < 0.0 || uv.x > 1.0 || uv.y > 1.0 || depth <= 0.0 || depth > 1.0);
}

// The average depth of the casters within radius texels around uv
// (reverse-Z: a caster is nearer the light, so deeper), and how many.
fn blockers(uv: vec2<f32>, layer: u32, depth: f32, radius: f32, spin: vec2<f32>) -> vec2<f32> {
    let size = 1.0 / frame.shadow.x;
    let turn = spin * radius;
    var sum = 0.0;
    var n = 0.0;
    for (var i = 0; i < SHADOW_TAPS; i = i + 1) {
        let p = clamp(uv * size + shadow_offset(i, turn), vec2<f32>(0.0), vec2<f32>(size - 1.0));
        let d = textureLoad(shadow_map, vec2<i32>(p), i32(layer), 0);
        if (d > depth) {
            sum = sum + d;
            n = n + 1.0;
        }
    }
    return vec2<f32>(sum / max(n, 1.0), n);
}

fn shadow_filter(uv: vec2<f32>, layer: u32, depth: f32, radius: f32, spin: vec2<f32>) -> f32 {
    let turn = spin * (radius * frame.shadow.x);
    var s = 0.0;
    for (var i = 0; i < SHADOW_TAPS; i = i + 1) {
        s = s + textureSampleCompareLevel(shadow_map, shadow_sampler, uv + shadow_offset(i, turn), i32(layer), depth);
    }
    return s / f32(SHADOW_TAPS);
}

// Combine the map's one-texel reconstruction footprint with the
// projected light disk. A hard max would keep the penumbra unchanged
// for the first texel of separation, especially inside small rooms.
fn soft_radius(penumbra: f32) -> f32 {
    if (!game_filters()) {
        return clamp(penumbra, 1.0, MAX_FILTER_TEXELS);
    }
    return min(sqrt(1.0 + penumbra * penumbra), MAX_FILTER_TEXELS);
}

// Reverse-Z shadow maps: the caster nearest the light has the greatest
// depth, so a receiver is lit when its depth, pushed towards the light by
// the bias, is at least the stored one.
fn cascade_sample(world: vec3<f32>, n: vec3<f32>, c: u32, spin: vec2<f32>) -> f32 {
    let p = frame.cascades[c] * vec4<f32>(world + n * (frame.shadow.z * frame.cascade_texel[c]), 1.0);
    let uv = vec2<f32>(p.x * 0.5 + 0.5, 0.5 - p.y * 0.5);
    let depth = p.z + frame.shadow.y;
    if (!in_map(uv, depth)) {
        return 1.0;
    }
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
        radius = soft_radius(frame.soft.x * metres / texel);
    }
    return shadow_filter(uv, c, depth, radius, spin);
}

fn sun_cascade_visibility(world: vec3<f32>, n: vec3<f32>, view_dist: f32, spin: vec2<f32>) -> f32 {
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
    let shade = cascade_sample(world, n, c, spin);
    var near = 0.0;
    if (c > 0u) { near = frame.cascade_splits[c - 1u]; }
    let far = frame.cascade_splits[c];
    if (c + 1u < frame.counts.y) {
        // Pay for a second PCSS evaluation only inside a shared band.
        let start = far - (far - near) * frame.cluster_z.w;
        if (view_dist <= start) { return shade; }
        let outer = cascade_sample(world, n, c + 1u, spin);
        return mix(shade, outer, smoothstep(start, far, view_dist));
    }
    // Match the canopy fade over the last 13% of the outer cascade.
    return mix(shade, 1.0, smoothstep(mix(near, far, 0.87), far, view_dist));
}

fn sun_shadow(world: vec3<f32>, n: vec3<f32>, view_dist: f32, spin: vec2<f32>) -> f32 {
    return sun_cascade_visibility(world,n,view_dist,spin)*cloud_visibility(world);
}

// A virtual face covers four quadrants. Page numbers are one based. A
// repeated page covers a whole face at half resolution under pressure.
fn paged_shadow(i: u32, receiver: vec3<f32>, spin: vec2<f32>) -> f32 {
    let face = shadow_table.faces[i];
    let p = face.matrix * vec4<f32>(receiver, 1.0);
    if (p.w <= 0.0) { return 1.0; }
    let q = p.xyz / p.w;
    var uv = vec2<f32>(q.x * 0.5 + 0.5, 0.5 - q.y * 0.5);
    let depth = q.z + frame.shadow.w;
    if (!in_map(uv, depth)) { return 1.0; }
    let ids = face.pages;
    let right = uv.x >= 0.5;
    let bottom = uv.y >= 0.5;
    let page = select(select(ids.x, ids.y, right), select(ids.z, ids.w, right), bottom);
    if (page == 0u) { return 1.0; }
    let index = page - 1u;
    let layer = i32(frame.counts.w + (index >> 2u));
    let size = frame.cluster.w;
    let origin = vec2<f32>(f32(index & 1u), f32((index >> 1u) & 1u)) * size;
    var pixels = size;
    var limit = MAX_FILTER_TEXELS;
    if (ids.x == 0u || ids.x != ids.y) {
        // Same overlap as pageScale. Project into the interior so PCF
        // and blocker search can cross a tile boundary without a seam.
        let border = min(11.0, floor(size / 8.0));
        let scale = 1.0 - 2.0 * border / size;
        let tile = select(vec2<f32>(0.0), vec2<f32>(1.0), uv >= vec2<f32>(0.5));
        uv = (uv * 2.0 - tile - vec2<f32>(0.5)) * scale + vec2<f32>(0.5);
        pixels = 2.0 * size * scale;
        limit = min(limit, border - 0.5);
    }
    let sp = face.params;
    var radius = 1.0;
    if (sp.w > 0.0) {
        var sum = 0.0;
        var hits = 0.0;
        for (var tap = 0; tap < SHADOW_TAPS; tap++) {
            let at = clamp(uv * size + shadow_offset(tap, spin * limit), vec2<f32>(0.0), vec2<f32>(size - 1.0));
            let d = textureLoad(shadow_map, vec2<i32>(origin + at), layer, 0);
            if (d > depth) {
                sum += d;
                hits += 1.0;
            }
        }
        if (hits == 0.0) { return 1.0; }
        let db = sp.y / (sum / hits + sp.x);
        let penumbra = sp.w * max(p.w - db, 0.0) / max(db, 1e-3);
        radius = min(limit, soft_radius(penumbra * sp.z / p.w * pixels));
    }
    let turn = spin * (radius / size);
    var visibility = 0.0;
    for (var tap = 0; tap < SHADOW_TAPS; tap++) {
        let at = clamp((uv + shadow_offset(tap, turn)) * size, vec2<f32>(0.5), vec2<f32>(size - 0.5));
        visibility += textureSampleCompareLevel(shadow_map, shadow_sampler, (origin + at) * frame.shadow.x, layer, depth);
    }
    return visibility / f32(SHADOW_TAPS);
}

// The shadow of a point or spot light from shadow slot i.
fn slot_shadow(i: u32, world: vec3<f32>, n: vec3<f32>, dist: f32, spin: vec2<f32>) -> f32 {
    if (frame.cluster.w > 0.0) {
        return paged_shadow(i, world + n * (frame.shadow.z * 0.02 * dist), spin);
    }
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
        radius = soft_radius(penumbra * sp.z / dr * size);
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

// Area lights: the GGX lobe and the diffuse cosine integrated over the
// light's polygon with linearly transformed cosines (Heitz, Dupuy, Hill and
// Neubelt 2016). A rectangle is four corners; a disc an octagon of the
// same area.

// ltc_cell unpacks a cell's inverse matrix terms m00, m02, m20, m22.
fn ltc_cell(c: vec4<u32>) -> vec4<f32> {
    return vec4<f32>(unpack2x16float(c.x), unpack2x16float(c.y));
}

// ltc_edge is the vector form factor of the arc from a to b, unit vectors:
// cross(a, b) times a rational fit of acos(x) / sin(acos(x)) / 2pi.
fn ltc_edge(a: vec3<f32>, b: vec3<f32>) -> vec3<f32> {
    let x = dot(a, b);
    let y = abs(x);
    let p = 0.8543985 + (0.4965155 + 0.0145206 * y) * y;
    let q = 3.4175940 + (4.1616724 + y) * y;
    var th = p / q;
    if (x <= 0.0) {
        th = 0.5 * inverseSqrt(max(1.0 - x * x, 1e-7)) - th;
    }
    return cross(a, b) * th;
}

// area_form_factor is the integral of the clamped cosine over the polygon
// of count corners (around the light's front, relative to the shaded
// point, in the frame of its normal and view) after minv; front says the
// point is in front of the light. A polygon across the horizon is clipped
// to it first.
fn area_form_factor(minv: mat3x3<f32>, corners: array<vec3<f32>, 8>, count: u32, front: bool) -> f32 {
    var p: array<vec3<f32>, 9>;
    var lo = 1e30;
    var hi = -1e30;
    for (var i = 0u; i < count; i = i + 1u) {
        p[i] = minv * corners[i];
        lo = min(lo, p[i].z);
        hi = max(hi, p[i].z);
    }
    if (hi <= 0.0) {
        return 0.0;
    }
    var n = count;
    if (lo < 0.0) {
        // Sutherland-Hodgman against z = 0.
        var c: array<vec3<f32>, 9>;
        n = 0u;
        for (var i = 0u; i < count; i = i + 1u) {
            let a = p[i];
            let b = p[(i + 1u) % count];
            if (a.z >= 0.0) {
                c[n] = a;
                n = n + 1u;
            }
            if ((a.z >= 0.0) != (b.z >= 0.0)) {
                c[n] = mix(a, b, a.z / (a.z - b.z));
                n = n + 1u;
            }
        }
        p = c;
    }
    var f = vec3<f32>(0.0);
    var a = normalize(p[0]);
    let first = a;
    for (var i = 1u; i <= n; i = i + 1u) {
        var b = first;
        if (i < n) {
            b = normalize(p[i]);
        }
        f = f + ltc_edge(a, b);
        a = b;
    }
    // Corners around the light's front turn the other way seen from it.
    return max(select(f.z, -f.z, front), 0.0);
}

// area_light adds the area light at index k. Its shadow is seen from its
// centre, its front's in its slot and its back's in the next.
fn area_light(k: u32, world: vec3<f32>, n: vec3<f32>, v: vec3<f32>, diffuse: vec3<f32>, f0: vec3<f32>, rough: f32, spin: vec2<f32>) -> vec3<f32> {
    let at = lights[k].position_range;
    let shape = lights[k].direction_type;
    let kind = u32(shape.w + 0.5);
    let to = world - at.xyz;
    let front = dot(to, shape.xyz) > 0.0;
    if (!front && (kind & 1u) == 0u) {
        return vec3<f32>(0.0);
    }
    let half_side = lights[k].cone;
    let right = half_side.xyz;
    let w = length(right);
    let up = cross(shape.xyz, right) * (half_side.w / w);
    // The range is measured from the closest point of the light.
    var local = vec2<f32>(dot(to, right), dot(to, up)) / vec2<f32>(w * w, half_side.w * half_side.w);
    if (kind >= 4u) {
        local = local / max(length(local), 1.0);
    } else {
        local = clamp(local, vec2<f32>(-1.0), vec2<f32>(1.0));
    }
    let off = to - right * local.x - up * local.y;
    let f = dot(off, off) / (at.w * at.w);
    if (f >= 1.0) {
        return vec3<f32>(0.0);
    }
    var window = (1.0 - f * f) * (1.0 - f * f);
    let slot = lights[k].color_shadow.w;
    if (slot >= 0.0) {
        window = window * slot_shadow(u32(slot) + select(1u, 0u, front), world, n, length(to), spin);
        if (window <= 0.0) {
            return vec3<f32>(0.0);
        }
    }
    var corners: array<vec3<f32>, 8>;
    var count = 4u;
    let c = -to;
    if (kind >= 4u) {
        // An octagon of the disc's area: its corners sqrt(pi / (2 sqrt 2))
        // of the radius out.
        count = 8u;
        for (var i = 0u; i < 8u; i = i + 1u) {
            let t = f32(i) * 0.7853982;
            corners[i] = c + (right * cos(t) + up * sin(t)) * 1.0539074;
        }
    } else {
        corners[0] = c - right - up;
        corners[1] = c + right - up;
        corners[2] = c + right + up;
        corners[3] = c - right + up;
    }
    // The frame of the normal and the view.
    let nv = dot(n, v);
    var t1 = v - n * nv;
    if (dot(t1, t1) < 1e-8) {
        t1 = select(vec3<f32>(1.0, 0.0, 0.0), vec3<f32>(0.0, 1.0, 0.0), abs(n.x) > 0.9) - n * select(n.x, n.y, abs(n.x) > 0.9);
    }
    t1 = normalize(t1);
    let frame_t = transpose(mat3x3<f32>(t1, cross(n, t1), n));
    for (var i = 0u; i < count; i = i + 1u) {
        corners[i] = frame_t * corners[i];
    }
    // The table's cells, bilinearly: 64 roughnesses by 64 view angles.
    let at = clamp(vec2<f32>(rough, sqrt(1.0 - clamp(nv, 0.0, 1.0))), vec2<f32>(0.0), vec2<f32>(1.0)) * 63.0;
    let c0 = vec2<u32>(floor(at));
    let c1 = min(c0 + vec2<u32>(1u), vec2<u32>(63u));
    let w = at - floor(at);
    let a = ltc_table[c0.x + c0.y * 64u];
    let b = ltc_table[c1.x + c0.y * 64u];
    let c = ltc_table[c0.x + c1.y * 64u];
    let d = ltc_table[c1.x + c1.y * 64u];
    let m = mix(mix(ltc_cell(a), ltc_cell(b), w.x), mix(ltc_cell(c), ltc_cell(d), w.x), w.y);
    let lobe = mix(mix(unpack2x16float(a.z), unpack2x16float(b.z), w.x), mix(unpack2x16float(c.z), unpack2x16float(d.z), w.x), w.y);
    let minv = mat3x3<f32>(vec3<f32>(m.x, 0.0, m.y), vec3<f32>(0.0, 1.0, 0.0), vec3<f32>(m.z, 0.0, m.w));
    let spec = area_form_factor(minv, corners, count, front) * (f0 * lobe.x + (vec3<f32>(1.0) - f0) * lobe.y);
    let diff = area_form_factor(mat3x3<f32>(vec3<f32>(1.0, 0.0, 0.0), vec3<f32>(0.0, 1.0, 0.0), vec3<f32>(0.0, 0.0, 1.0)), corners, count, front);
    return lights[k].color_shadow.rgb * (window * (diffuse * diff + spec));
}

// point_light adds the light at index k, or the area light there. It
// reads each field where it is used: a light behind the surface or out of
// reach costs one read, and fewer values are held while the shadow is
// filtered.
fn point_light(k: u32, world: vec3<f32>, n: vec3<f32>, v: vec3<f32>, diffuse: vec3<f32>, f0: vec3<f32>, rough: f32, spin: vec2<f32>, scatter: vec4<f32>) -> vec3<f32> {
    if (lights[k].direction_type.w > 1.5) {
        return area_light(k, world, n, v, diffuse, f0, rough, spin);
    }
    let at = lights[k].position_range;
    let d = at.xyz - world;
    let dist2 = max(dot(d, d), 1e-4);
    let f = dist2 / (at.w * at.w);
    if (f >= 1.0 || (scatter.w == 0.0 && dot(n, d) <= 0.0)) {
        return vec3<f32>(0.0);
    }
    let dir = d * inverseSqrt(dist2);
    let window = 1.0 - f * f;
    var atten = window * window / dist2;
    var slot = lights[k].color_shadow.w;
    let spot = lights[k].direction_type;
    if (spot.w > 0.5) {
        let cone = lights[k].cone.xy;
        let s = clamp((dot(-dir, spot.xyz) - cone.x) * cone.y, 0.0, 1.0);
        atten = atten * s * s;
    } else if (slot >= 0.0) {
        slot = slot + f32(cube_face(-d));
    }
    if (atten > 0.0 && slot >= 0.0) {
        atten = atten * slot_shadow(u32(slot), world, n, sqrt(dist2), spin);
    }
    if (atten <= 0.0) {
        return vec3<f32>(0.0);
    }
    return shade_scatter(n, v, dir, lights[k].color_shadow.rgb * atten, diffuse, f0, rough, scatter);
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
#include "screen_shadows.wgsl"

// The four angled blockers use the encoding in dynamicgi.packPlane.
fn gi_wall_weight(wall: f32, delta: vec3<f32>, cell: vec3<f32>, radius: f32) -> f32 {
    let bits = bitcast<u32>(wall)-0x00800000u;
    let distance = f32(bits>>20u)*(radius/1023.0);
    let e = vec2<f32>(f32(bits&1023u),f32((bits>>10u)&1023u))*(2.0/1023.0)-1.0;
    var n = vec3<f32>(e,1.0-abs(e.x)-abs(e.y));
    if (n.z<0.0) {
        let signXY = select(vec2<f32>(-1.0),vec2<f32>(1.0),e>=vec2<f32>(0.0));
        n = vec3<f32>((1.0-abs(e.yx))*signXY,n.z);
    }
    n = normalize(n);
    let thickness = max(length(cell*n),0.001);
    let crossed = dot(delta,n)-distance;
    return 1.0-smoothstep(0.005,0.12,crossed/thickness);
}

// E(n)/pi from the irradiance volume at p: its probes' coefficients
// interpolated trilinearly (clamped to the box), evaluated at n.
fn gi_irradiance(p: vec3<f32>, n: vec3<f32>) -> vec3<f32> {
    let res = vec3<i32>(frame.gi_res.xyz);
    let ext = frame.gi_max.xyz - frame.gi_min.xyz;
    let top = vec3<f32>(max(res - vec3<i32>(1), vec3<i32>(0)));
    let cell = ext/max(top,vec3<f32>(1.0));
    let radius = length(cell);
    // Sample on the lit side. Probes behind a curved receiver can sit
    // inside the object and see none of the surrounding illumination.
    let samplePos = select(p,p+n*cell*0.45,frame.gi_res.w!=0u);
    let g = clamp((samplePos - frame.gi_min.xyz) / max(ext, vec3<f32>(1e-6)) * top, vec3<f32>(0.0), top);
    let i0 = min(vec3<i32>(floor(g)), max(res - vec3<i32>(2), vec3<i32>(0)));
    let f = g - vec3<f32>(i0);
    let i1 = min(i0 + vec3<i32>(1), res - vec3<i32>(1));
    // The basis at n, applied probe by probe: the sum is that of the
    // interpolated coefficients, with fewer values held.
    let basis = vec4<f32>(0.282095, 0.488603 * n.yzx);
    var sum = vec3<f32>(0.0);
    var total = 0.0;
    for (var corner = 0; corner < 8; corner = corner + 1) {
        let bit = vec3<i32>(corner & 1, (corner >> 1u) & 1, (corner >> 2u) & 1);
        let at = select(i0, i1, bit == vec3<i32>(1));
        let wv = select(vec3<f32>(1.0) - f, f, bit == vec3<i32>(1));
        let k = u32(at.x + res.x * (at.y + res.y * at.z)) * 3u;
        let c = vec3<f32>(dot(gi_probes[k], basis), dot(gi_probes[k + 1u], basis), dot(gi_probes[k + 2u], basis));
        var weight = wv.x * wv.y * wv.z;
        if (frame.gi_res.w != 0u) {
            let hist = u32(res.x*res.y*res.z)*3u+k;
            let pos = gi_probes[hist];
            let neg = gi_probes[hist+1u];
            if (pos.w>0.0) {
                let delta = samplePos - (frame.gi_min.xyz+vec3<f32>(at)*cell);
                let reach = select(neg.xyz,pos.xyz,delta>=vec3<f32>(0.0));
                // Fade the contribution of probes across opaque walls.
                let beyond = (abs(delta)-reach)/max(cell,vec3<f32>(0.001));
                weight *= 1.0-smoothstep(0.01,0.23,max(beyond.x,max(beyond.y,beyond.z)));
                // A diagonal wall can cut a cell before any single
                // coordinate of the receiver exceeds the axial reach.
                let walls = gi_probes[hist+2u];
                // Keep component reads static for the native shader reader.
                if (walls.x!=0.0) {
                    weight *= gi_wall_weight(walls.x,delta,cell,radius);
                    if (walls.y!=0.0) { weight *= gi_wall_weight(walls.y,delta,cell,radius); }
                    if (walls.z!=0.0) { weight *= gi_wall_weight(walls.z,delta,cell,radius); }
                    if (walls.w!=0.0) { weight *= gi_wall_weight(walls.w,delta,cell,radius); }
                }
            }
            total += weight;
        }
        sum = sum + c * weight;
    }
    if (frame.gi_res.w != 0u) { sum /= max(total,0.1); }
    return max(vec3<f32>(0.0), sum);
}
