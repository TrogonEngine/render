#include "cloud_shadow.wgsl"

// Soft shadows: percentage-closer soft shadows (Fernando, NVIDIA 2005).
// A blocker search finds the average depth of the casters around the
// receiver; the penumbra grows with the receiver's distance past them,
// and a rotated disk of comparison taps filters that wide. Game views
// share the rotation across pixels once temporal history is available.
// Other views use interleaved gradient noise for spatial coverage.
const SHADOW_TAPS: i32 = 12;
const MAX_FILTER_TEXELS: f32 = 10.0;

// The sine and cosine of the pixel's turn of the disk, which every shadow
// of a fragment shares.
fn shadow_spin(pos: vec2<f32>) -> vec2<f32> {
    let seed = fract(52.9829189 * fract(dot(floor(pos), vec2<f32>(0.06711056, 0.00583715))));
    var a = seed*6.2831853;
    if game_filters() && frame.temporal_weight>0.0 {
        // Integrate eight complementary rotations. Advance the disk
        // through a full turn so the taps sample all radial strata.
        let phase = frame.temporal_jitter.x*min(frame.output_size.x,frame.viewport.x)*0.5;
        a = 6.2831853*phase;
    }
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
    // Two fixed radii can print rings into a wide penumbra. A temporal
    // sequence covers the disk with twelve radii over eight rotations.
    let t = select(VOGEL[i], SHADOW_DISK[i], game_filters() && frame.temporal_weight==0.0);
    return vec2<f32>(t.x * turn.x - t.y * turn.y, t.y * turn.x + t.x * turn.y);
}

fn in_map(uv: vec2<f32>, depth: f32) -> bool {
    return !(uv.x < 0.0 || uv.y < 0.0 || uv.x > 1.0 || uv.y > 1.0 || depth <= 0.0 || depth > 1.0);
}

// The average depth of the casters within radius texels around uv
// (reverse-Z: a caster is nearer the light, so deeper), and how many.
fn blockers(uv: vec2<f32>, layer: u32, depth: f32, radius: f32, spin: vec2<f32>, slope: vec2<f32>) -> vec2<f32> {
    let size = 1.0 / frame.shadow.x;
    let turn = spin * radius;
    var sum = 0.0;
    var n = 0.0;
    for (var i = 0; i < SHADOW_TAPS; i = i + 1) {
        let p = clamp(uv * size + shadow_offset(i, turn), vec2<f32>(0.0), vec2<f32>(size - 1.0));
        let d = textureLoad(shadow_map, vec2<i32>(p), i32(layer), 0);
        let dz = dot(floor(p)+0.5-uv*size,slope);
        if (d > depth+dz) {
            sum = sum + d-dz;
            n = n + 1.0;
        }
    }
    return vec2<f32>(sum / max(n, 1.0), n);
}

fn shadow_filter(uv: vec2<f32>, layer: u32, depth: f32, radius: f32, spin: vec2<f32>, slope: vec2<f32>) -> f32 {
    let turn = spin * radius;
    var s = 0.0;
    for (var i = 0; i < SHADOW_TAPS; i = i + 1) {
        let offset = shadow_offset(i, turn);
        s = s + textureSampleCompareLevel(shadow_map, shadow_sampler, uv + offset*frame.shadow.x, i32(layer), depth+dot(offset,slope));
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
    // The fixed depth offset alone can skip the first ten centimetres
    // of a near shadow. Limit it to three texels along the light direction:
    // fewer let the floor darken the foot of a wall that stands on it.
    let depth = p.z + min(frame.shadow.y, 3.0 * frame.cascade_texel[c] / frame.cascade_depth[c]);
    if (!in_map(uv, depth)) {
        return 1.0;
    }
    // Project the tangent plane into the orthographic map. Compare each
    // tap to the depth on that plane, not the depth at the centre. This
    // prevents a sloping wall from becoming its own blocker. The Y sign
    // changes from NDC to texture space. Limit extrapolation near grazing.
    var slope = vec2<f32>(0.0);
    if game_filters() {
        let texel = frame.cascade_texel[c];
        let span = frame.cascade_depth[c];
        let projected = (frame.cascades[c]*vec4<f32>(n,0.0)).xyz;
        let normal = projected.xy*(0.5*texel/frame.shadow.x);
        let cosine = projected.z*span;
        let scale = texel/(span*max(0.12,abs(cosine)));
        slope = vec2<f32>(-normal.x,normal.y)*select(-scale,scale,cosine>=0.0);
    }
    // A rotating spiral can favour one side of a thin caster. For soft
    // sunlight with temporal history, refine mixed coverage with the
    // opposite offsets. Uniform regions retain their single disk.
    let refine = game_filters() && frame.temporal_weight > 0.0 && frame.soft.x > 0.0;
    var radius = 1.0;
    if (frame.soft.x > 0.0) {
        // Casters up to 8 m towards the sun can widen the penumbra.
        let texel = frame.cascade_texel[c];
        let search = clamp(frame.soft.x * 8.0 / texel, 1.5, MAX_FILTER_TEXELS);
        let b = blockers(uv, c, depth, search, spin, slope);
        if (b.y == 0.0) {
            return 1.0;
        }
        var blocker = b.x;
        if refine && b.y < f32(SHADOW_TAPS) {
            let opposite = blockers(uv, c, depth, search, -spin, slope);
            // Weight by actual blocker count. One half can have no hits.
            blocker = (b.x*b.y + opposite.x*opposite.y) / (b.y + opposite.y);
        }
        let metres = (blocker - depth) * frame.cascade_depth[c];
        radius = soft_radius(frame.soft.x * metres / texel);
    }
    let coverage = shadow_filter(uv, c, depth, radius, spin, slope);
    if refine && coverage > 0.0 && coverage < 1.0 {
        return 0.5 * (coverage + shadow_filter(uv, c, depth, radius, -spin, slope));
    }
    return coverage;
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
