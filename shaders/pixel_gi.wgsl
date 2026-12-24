// Per-pixel indirect diffuse light, first stage: one cosine-distributed
// path for each cell of the half-resolution grid. pixel_gi_filter.wgsl
// accumulates and smooths the result, pixel_gi_resolve.wgsl brings it to
// full resolution. rt_out is the buffer of pixel_gi_data.wgsl here, and
// rt_irradiance the environment's filtered specular map: a path that
// leaves the scene needs radiance.
#include "rt.wgsl"
#include "pixel_gi_data.wgsl"

// Longer paths matter where a hit is out of view: the rest end at a
// surface with accumulated light, or by chance once they carry little.
const PG_SEGMENTS: u32 = 8u;
// Lights weighed for each hit. More of them are sampled in strata.
const PG_LIGHTS: u32 = 32u;

fn pg_word(i: u32) -> u32 { return rt_out[i]; }

fn pg_cosine(n: vec3<f32>, u: vec2<f32>) -> vec3<f32> {
    let angle = 6.2831853 * u.x;
    let t = normalize(cross(n, select(vec3<f32>(0.0, 1.0, 0.0), vec3<f32>(1.0, 0.0, 0.0), abs(n.y) > 0.9)));
    return normalize(sqrt(u.y) * (cos(angle) * t + sin(angle) * cross(n, t)) + sqrt(1.0 - u.y) * n);
}

// Light a visible surface accumulated last frame. Reading it at a hit adds
// the remaining bounces without tracing them.
fn pg_cached(p: vec3<f32>, n: vec3<f32>) -> vec4<f32> {
    if (!pg_has_history()) { return vec4<f32>(0.0); }
    let old = pg_reproject(p);
    if (old.z <= 0.0) { return vec4<f32>(0.0); }
    let cells = pg_old_cells();
    let cell = min(vec2<i32>(old.xy) / 2, cells - vec2<i32>(1));
    let s = pg_surface(pg_at(pg_surfaces(true), 2u, cell, cells.x));
    if (s.z <= 0.0 || abs(s.z - old.z) > 0.01 + 0.01 * old.z || dot(s.n, n) < 0.8) { return vec4<f32>(0.0); }
    let l = pg_light(pg_at(pg_history(true), 4u, cell, cells.x));
    if (l.extra < 4.0) { return vec4<f32>(0.0); }
    return vec4<f32>(pg_color(l), 1.0);
}

#ifdef TROGON_LIGHT_EXTRAS
const PG_SOURCES: u32 = 3u; // the sun, one lamp and the moon
#else
const PG_SOURCES: u32 = 2u;
#endif

// Sunlight, and one local light picked in proportion to what it would add.
fn pg_direct(p: vec3<f32>, n: vec3<f32>, eye: vec3<f32>, u: vec2<f32>) -> vec3<f32> {
    var chosen = 0u;
    var local = vec3<f32>(0.0);
    var total = 0.0;
    var pick = 0.0;
    var xi = u.x;
    let count = frame.ray_light_count;
    let tries = min(count, PG_LIGHTS);
    let stride = f32(count) / f32(max(tries, 1u));
    for (var j = 0u; j < tries; j++) {
        let k = min(u32((f32(j) + select(0.0, u.y, count > tries)) * stride), count - 1u);
        let c = local_target(k, p, n, eye);
        let w = max(c.r, max(c.g, c.b));
        if (w <= 0.0) { continue; }
        total += w;
        let chance = w / total;
        if (xi < chance) {
            chosen = k;
            local = c;
            pick = w;
            xi = xi / chance;
        } else {
            xi = (xi - chance) / max(1.0 - chance, 0.000001);
        }
    }
    if (pick > 0.0) { local *= total * stride / pick; }

    var sum = vec3<f32>(0.0);
    // One call site for every shadow ray: some compilers inline each.
    for (var k = 0u; k < PG_SOURCES; k++) {
        var light = local;
        var dir = vec3<f32>(0.0, 1.0, 0.0);
        var reach = 0.0;
        if (k == 0u) {
            let to_sun = -frame.sun_dir.xyz;
            let nl = dot(n, to_sun);
            if (nl <= 0.0 || !hit_shares(frame.light_extra.y)) { continue; }
            light = frame.sun_color.rgb * (nl * cloud_visibility(p));
            dir = normalize(to_sun);
            reach = RT_FAR;
#ifdef TROGON_LIGHT_EXTRAS
        } else if (k == 2u) {
            // The second directional light.
            let nl = -dot(n, frame.moon_dir.xyz);
            if (nl <= 0.0 || !hit_shares(frame.light_extra.z)) { continue; }
            light = frame.moon_color.rgb * (nl * moon_cloud_visibility(p));
            dir = -frame.moon_dir.xyz;
            reach = RT_FAR;
#endif
        } else if (pick > 0.0 && rt_lights[chosen].color_shadow.w >= 0.0) {
            let beam = rt_lights[chosen].position_range.xyz - p;
            let extent = length(beam);
            if (extent > 0.002) {
                dir = beam / extent;
                reach = extent - 0.001;
            }
        }
        if (all(light <= vec3<f32>(0.0))) { continue; }
        var open = 1.0;
        if (reach > 0.0) { open = visibility(p, dir, reach, false); }
        sum += light * open;
    }
    return sum;
}

fn pg_path(start: vec3<f32>, first: vec3<f32>, id: vec2<u32>, turn: u32) -> vec3<f32> {
    var sum = vec3<f32>(0.0);
    var beta = vec3<f32>(1.0);
    var o = start;
    var d = first;
    for (var k = 0u; k < PG_SEGMENTS; k++) {
        let hit = primary_hit(o, d, RT_FAR);
        if (!hit.hit) {
            // Half the roughness range: sharp enough, with little noise.
            sum += beta * textureSampleLevel(rt_irradiance, rt_sampler, d, 0, 0.5 * frame.env.z).rgb * frame.env.x;
            break;
        }
        let p = o + d * hit.t;
        var n = hit_normal(hit);
        if (dot(n, d) > 0.0) { n = -n; }
        o = p + n * (0.001 + 0.0001 * hit.t);
        let inst = rt_instances[hit.inst];
        // Metals reflect this much too. Treat them as diffuse in a bounce.
        let albedo = clamp(inst.albedo.rgb * ray_map(hit, 7u, 1u) * surface_color(hit).rgb, vec3<f32>(0.0), vec3<f32>(1.0));
        sum += beta * inst.emission.rgb * ray_map(hit, 8u, 16u);
        beta *= albedo;
        if (all(beta < vec3<f32>(0.001))) { break; }
        take_surface(inst.albedo.w);
        sum += beta * pg_direct(o, n, -d, hash2(id, 211u + 4u * k + 977u * turn));
        let known = pg_cached(p, n);
        if (known.w > 0.0) {
            sum += beta * known.rgb;
            break;
        }
        if (k + 1u == PG_SEGMENTS) {
            // The irradiance volume stands in for the rest where there is one.
            if (frame.gi_min.w > 0.5 && all(p >= frame.gi_min.xyz) && all(p <= frame.gi_max.xyz)) {
                sum += beta * gi_irradiance(p, n);
            }
            break;
        }
        if (k > 0u) {
            let keep = clamp(max(beta.r, max(beta.g, beta.b)), 0.05, 1.0);
            if (hash2(id, 213u + 4u * k + 977u * turn).x >= keep) { break; }
            beta /= keep;
        }
        d = pg_cosine(n, hash2(id, 212u + 4u * k + 977u * turn));
    }
    return sum;
}

// The view-space step from px to the next pixel along an axis, on its
// surface. Depth is linear in the image over a plane, so difference towards
// the side whose two pixels continue to this one. At a crease the nearer
// side in depth can be the other face.
fn pg_step(px: vec2<i32>, p: vec3<f32>, axis: vec2<i32>) -> vec3<f32> {
    let last = vec2<i32>(frame.viewport.xy) - vec2<i32>(1);
    let d = textureLoad(rt_depth, px, 0);
    var bend = vec2<f32>(3.0e38);
    for (var k = 0; k < 2; k++) {
        let way = axis * (2 * k - 1);
        let near = px + way;
        if (any(near < vec2<i32>(0)) || any(near > last)) { continue; }
        let far = near + way;
        let a = textureLoad(rt_depth, near, 0);
        var b = 2.0 * a - d;
        if (all(far >= vec2<i32>(0)) && all(far <= last)) { b = textureLoad(rt_depth, far, 0); }
        let miss = abs(2.0 * a - b - d) + 0.0001 * abs(a - d);
        if (k == 0) { bend.x = miss; } else { bend.y = miss; }
    }
    if (bend.x < bend.y) { return p - view_pos(px - axis); }
    return view_pos(px + axis) - p;
}

fn pg_normal(px: vec2<i32>, p: vec3<f32>) -> vec3<f32> {
    let n = normalize(cross(pg_step(px, p, vec2<i32>(0, 1)), pg_step(px, p, vec2<i32>(1, 0))));
    return select(n, -n, dot(n, p) > 0.0);
}

fn pg_store(i: u32, l: PgLight) {
    let w = pg_encode(l);
    rt_out[i] = w.x;
    rt_out[i + 1u] = w.y;
    rt_out[i + 2u] = w.z;
    rt_out[i + 3u] = w.w;
}

@compute @workgroup_size(8, 8)
fn cs_indirect(@builtin(global_invocation_id) id: vec3<u32>) {
    let cells = pg_cells();
    let cell = vec2<i32>(id.xy);
    if (any(cell >= cells)) { return; }
    let light_at = pg_at(PG_A, 4u, cell, cells.x);
    let surface_at = pg_at(pg_surfaces(false), 2u, cell, cells.x);
    let px = pg_pixel(cell);
    let depth = textureLoad(rt_depth, px, 0);
    if (depth <= 0.0) {
        rt_out[surface_at] = 0u;
        rt_out[surface_at + 1u] = 0u;
        pg_store(light_at, PgLight(vec4<f32>(0.0), vec2<f32>(0.0), 0.0));
        return;
    }
    let p = view_pos(px);
    let n = normalize((vec4<f32>(pg_normal(px, p), 0.0) * frame.view).xyz);
    let at = frame.inv_view_proj * vec4<f32>((vec2<f32>(px) + 0.5) * frame.viewport.zw * vec2<f32>(2.0, -2.0) + vec2<f32>(-1.0, 1.0), depth, 1.0);
    let turn = pg_word(4u);
    // Each cell steps through its own shift of a sequence that fills the
    // square evenly, so few frames already cover the hemisphere.
    let u = fract(hash2(id.xy, 71u) + f32(turn & 1023u) * vec2<f32>(0.754877666, 0.569840291));
    let d = pg_cosine(n, u);
    let world = at.xyz / at.w;
    // Leave the surface towards the eye as well: at the foot of a wall the
    // normal alone can keep the start on the other face.
    let clear = 0.001 * length(p) + 0.003;
    var light = pg_path(world + n * clear + normalize(frame.camera_pos.xyz - world) * clear, d, id.xy, turn);
    // Bound rare bright samples relative to what the picture can show.
    let limit = 32.0 / max(frame.env.y, 0.0001);
    let peak = max(light.r, max(light.g, light.b));
    if (peak > limit) { light *= limit / peak; }
    let c = pg_split(light);
    rt_out[surface_at] = bitcast<u32>(-p.z);
    rt_out[surface_at + 1u] = pg_encode_normal(n);
    pg_store(light_at, PgLight(vec4<f32>(d * c.x, c.x), c.yz, 0.0));
}
