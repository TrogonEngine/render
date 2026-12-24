// Capsule shadows (god3.capsule_shadow): draws a box around each capsule
// and darkens the ambient occlusion of what the prepass depth shows in it.
// Two terms, both in closed form, so there is no noise to filter:
// - sky_hidden is the cosine-weighted share of the hemisphere the capsule
//   covers. It is the line integral of a thin tube light (Heitz and Hill,
//   "Real-Time Line- and Disk-Light Shading with Linearly Transformed
//   Cosines", 2017) with the light turned into darkness.
// - cone_hidden is the share of a cone of light the capsule covers, for ambient
//   light that mostly comes from one side (Iwanicki, "Lighting Technology
//   of The Last of Us", SIGGRAPH 2013).
#include "frame.wgsl"
#include "ao_pass.wgsl"

struct CapsuleOut {
    @builtin(position) clip: vec4<f32>,
    @location(0) @interpolate(flat) a: vec4<f32>,      // view space; w radius
    @location(1) @interpolate(flat) b: vec4<f32>,      // view space; w strength
    @location(2) @interpolate(flat) light: vec4<f32>,  // towards the light; w its share
    @location(3) @interpolate(flat) params: vec4<f32>, // x tangent of the cone, y reach, z contact, w reach along the light
};

@vertex
fn vs_main(@builtin(vertex_index) i: u32, @location(0) a: vec4<f32>, @location(1) b: vec4<f32>,
           @location(2) light: vec4<f32>, @location(3) params: vec4<f32>) -> CapsuleOut {
    var quad = array<vec2<f32>, 6>(vec2<f32>(-1.0, -1.0), vec2<f32>(1.0, -1.0), vec2<f32>(1.0, 1.0),
        vec2<f32>(-1.0, -1.0), vec2<f32>(1.0, 1.0), vec2<f32>(-1.0, 1.0));
    let q = quad[i % 6u];
    let face = i / 6u;
    let side = select(-1.0, 1.0, face % 2u == 0u);
    var p = vec3<f32>(q.x * side, q.y, side);
    if (face / 2u == 1u) { p = p.zxy; }
    if (face / 2u == 2u) { p = p.yzx; }
    // The box lies along the light, or else along the capsule, and reaches
    // further on the side the shadow falls to.
    let half_axis = 0.5 * (b.xyz - a.xyz);
    let half_length = length(half_axis);
    var z = vec3<f32>(0.0, 1.0, 0.0);
    if (light.w > 0.0) { z = -light.xyz; } else if (half_length > 1e-6) { z = half_axis / half_length; }
    var x = cross(select(vec3<f32>(1.0, 0.0, 0.0), vec3<f32>(0.0, 1.0, 0.0), abs(z.x) > 0.9), z);
    let across = half_axis - z * dot(half_axis, z);
    if (dot(across, across) > 1e-6 * half_length * half_length) { x = across; }
    x = normalize(x);
    let extent = vec3<f32>(abs(dot(half_axis, x)) + params.y, params.y,
        abs(dot(half_axis, z)) + select(params.y, params.w, p.z > 0.0));
    let world = 0.5 * (a.xyz + b.xyz) + x * p.x * extent.x + cross(z, x) * p.y * extent.y + z * p.z * extent.z;
    var out: CapsuleOut;
    out.clip = frame.view_proj * vec4<f32>(world, 1.0);
    out.a = vec4<f32>((frame.view * vec4<f32>(a.xyz, 1.0)).xyz, a.w);
    out.b = vec4<f32>((frame.view * vec4<f32>(b.xyz, 1.0)).xyz, b.w);
    out.light = vec4<f32>((frame.view * vec4<f32>(light.xyz, 0.0)).xyz, light.w);
    out.params = params;
    return out;
}

fn view_pos(px: vec2<i32>) -> vec3<f32> {
    let q = clamp(px, vec2<i32>(0), vec2<i32>(frame.viewport.xy) - vec2<i32>(1));
    let uv = (vec2<f32>(q) + 0.5) * frame.viewport.zw;
    let at = frame.inv_proj * vec4<f32>(uv.x * 2.0 - 1.0, 1.0 - uv.y * 2.0, max(textureLoad(scene_depth, q, 0), 1e-7), 1.0);
    return at.xyz / at.w;
}

// The step to the next pixel on the side that stays on the same surface.
fn surface_step(px: vec2<i32>, d: vec2<i32>, p: vec3<f32>) -> vec3<f32> {
    let next = view_pos(px + d) - p;
    let last = p - view_pos(px - d);
    // At the image's edge the clamped neighbour is the pixel itself.
    let back = dot(next, next) == 0.0 || dot(last, last) > 0.0 && abs(last.z) < abs(next.z);
    return select(next, last, back);
}

// How much of the light that reaches a surface of normal n the capsule
// from a to b hides. The surface is the origin.
fn sky_hidden(a: vec3<f32>, b: vec3<f32>, radius: f32, n: vec3<f32>, near: vec3<f32>) -> f32 {
    // The end that shows when looking along the axis, as a sphere.
    let d2 = max(dot(near, near), radius * radius);
    let ball = radius * radius / d2 * max(dot(n, near) / sqrt(d2), 0.0);
    let along = b - a;
    let len = length(along);
    if (len < 1e-4) { return min(ball, 1.0); }
    let t = along / len;
    // The round ends add pi r^2 to the outline: as much as pi/4 r at each tip.
    var l1 = dot(a, t) - 0.7853982 * radius;
    var l2 = dot(b, t) + 0.7853982 * radius;
    let foot = a - t * dot(a, t);
    let d = max(length(foot), radius);
    let up = dot(foot, n);
    let slope = dot(t, n);
    // Only what stands above the surface hides light.
    if (abs(slope) > 1e-5) {
        let cut = -up / slope;
        if (slope > 0.0) { l1 = max(l1, cut); } else { l2 = min(l2, cut); }
    } else if (up <= 0.0) {
        return 0.0;
    }
    if (l2 <= l1) { return 0.0; }
    let s1 = 1.0 / (d * d + l1 * l1);
    let s2 = 1.0 / (d * d + l2 * l2);
    let across = (l2 * s2 - l1 * s1) / d + (atan(l2 / d) - atan(l1 / d)) / (d * d);
    let strip = radius / 3.14159265 * (across * up + (s1 - s2) * d * slope);
    let end_on = 1.0 - length(foot) / sqrt(max(dot(near, near), 1e-10));
    return clamp(strip + max(end_on, 0.0) * ball, 0.0, 1.0);
}

// The part of a unit disc on one side of a line at x.
fn disc_side(x: f32) -> f32 {
    let c = clamp(x, -1.0, 1.0);
    return 0.5 + (c * sqrt(1.0 - c * c) + asin(c)) / 3.14159265;
}

// Half the width of a ball in cone radii, from its squared distance.
fn ball_width(radius: f32, far2: f32, tangent: f32) -> f32 {
    return radius / (tangent * sqrt(max(far2 - radius * radius, 0.02 * far2)));
}

// The share of the cone around l, of the given tangent, that the capsule
// hides. near is its point closest to the surface.
fn cone_hidden(a0: vec3<f32>, b0: vec3<f32>, radius: f32, l: vec3<f32>, tangent: f32, near: vec3<f32>) -> f32 {
    var a = a0;
    var b = b0;
    var ha = dot(a, l);
    var hb = dot(b, l);
    let front = 0.5 * radius;
    if (max(ha, hb) <= front) { return 0.0; }
    if (ha < front) { a = mix(a, b, (front - ha) / (hb - ha)); ha = front; }
    if (hb < front) { b = mix(b, a, (front - hb) / (ha - hb)); hb = front; }
    // Seen along l the capsule is a strip across the disc of the cone.
    let qa = a / ha - l;
    let qb = b / hb - l;
    let e = qb - qa;
    let len = length(e);
    // Its width is the one it has where it passes closest to l.
    let s = clamp(-dot(qa, e) / max(len * len, 1e-10), 0.0, 1.0);
    let q = qa + e * s;
    let depth = 1.0 / mix(1.0 / ha, 1.0 / hb, s);
    let wide = ball_width(radius, (1.0 + dot(q, q)) * depth * depth, tangent);
    let t = e / max(len, 1e-5);
    let s1 = dot(qa, t) / tangent - 0.7853982 * wide;
    let s2 = dot(qb, t) / tangent + 0.7853982 * wide;
    let off = length(qa - t * dot(qa, t)) / tangent;
    let strip = (disc_side(off + wide) - disc_side(off - wide)) * (disc_side(s2) - disc_side(s1));
    // A nearer part can hide more, though it is further from l.
    let hn = dot(near, l);
    if (hn <= front) { return strip; }
    let c = length(near / hn - l) / tangent;
    let ball = ball_width(radius, dot(near, near), tangent);
    return max(strip, (disc_side(c + ball) - disc_side(c - ball)) * (2.0 * disc_side(0.7853982 * ball) - 1.0));
}

@fragment
fn fs_main(in: CapsuleOut) -> @location(0) vec4<f32> {
    let px = vec2<i32>(in.clip.xy);
    if (textureLoad(scene_depth, px, 0) <= 0.0) { discard; }
    let p = view_pos(px);
    let a = in.a.xyz - p;
    let b = in.b.xyz - p;
    let radius = in.a.w;
    let ab = b - a;
    let near = a + ab * clamp(-dot(a, ab) / max(dot(ab, ab), 1e-10), 0.0, 1.0);
    let away = length(near);
    if (away >= in.params.w) { discard; }
    var n = cross(surface_step(px, vec2<i32>(0, 1), p), surface_step(px, vec2<i32>(1, 0), p));
    if (dot(n, n) <= 0.0) { discard; }
    n = normalize(n);
    n = select(n, -n, dot(n, p) > 0.0);
    // What faces out of the capsule, on it or inside, is the character
    // itself. A floor inside faces in.
    let own = max(smoothstep(radius, 1.2 * radius, away), smoothstep(-0.1, 0.3, dot(n, near) / max(away, 1e-5)));
    if (own <= 0.0) { discard; }
    let share = in.light.w * smoothstep(0.0, 0.4, dot(n, in.light.xyz));
    // Both shadows fade out where the box ends.
    let close = in.params.z * (1.0 - smoothstep(0.6 * in.params.y, in.params.y, away));
    var hidden = 0.0;
    if (close > 0.0) { hidden = (1.0 - share) * close * sky_hidden(a, b, radius, n, near); }
    if (share > 0.0) {
        hidden += share * (1.0 - smoothstep(0.6 * in.params.w, in.params.w, away)) * cone_hidden(a, b, radius, in.light.xyz, in.params.x, near);
    }
    // A pattern of 16 keeps the 8 bits of the target from banding; the
    // lighting averages it away.
    let grain = (f32((px.x & 3) * 4 + (px.y & 3) * 7 % 16) / 16.0 - 0.5) / 255.0;
    return vec4<f32>(1.0 - in.b.w * own * hidden + grain, 1.0, 1.0, 1.0);
}
