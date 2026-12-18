// Screen-space ambient occlusion (god3.ssao, §6 indoor lighting): a
// normal-oriented hemisphere of 12 samples around each pixel's view-space
// position, rotated per pixel by a 4x4 pattern the opaque pass blurs away.
// The green channel is the sun's contact shadow: a short ray march
// through the depth buffer towards the sun, which catches the small
// contacts a shadow map is too coarse for (feet on the floor, a cup on a
// table).
#include "frame.wgsl"
#include "ao_pass.wgsl"
#include "fullscreen.wgsl"



@vertex
fn vs_main(@builtin(vertex_index) i: u32) -> @builtin(position) vec4<f32> {
    return fullscreen(i, 0.0);
}

fn view_pos(px: vec2<i32>) -> vec3<f32> {
    let size = vec2<i32>(frame.viewport.xy) - vec2<i32>(1);
    let q = clamp(px, vec2<i32>(0), size);
    let d = textureLoad(scene_depth, q, 0);
    let uv = (vec2<f32>(q) + 0.5) * frame.viewport.zw;
    let v = frame.inv_proj * vec4<f32>(uv.x * 2.0 - 1.0, 1.0 - uv.y * 2.0, max(d, 1e-7), 1.0);
    return v.xyz / v.w;
}

@fragment
fn fs_main(@builtin(position) pos: vec4<f32>) -> @location(0) vec4<f32> {
    let px = vec2<i32>(pos.xy);
    if (textureLoad(scene_depth, px, 0) <= 0.0) {
        return vec4<f32>(1.0);
    }
    let p = view_pos(px);
    var ao = 1.0;
    if (frame.soft.z > 0.5) {
        ao = occlusion(px, p);
    }
    var contact = 1.0;
    if (frame.soft.y > 0.0) {
        contact = contact_shadow(px, p);
    }
    return vec4<f32>(ao, contact, 0.0, 1.0);
}

const CONTACT_STEPS: i32 = 12;
const CONTACT_THICKNESS: f32 = 0.15;

fn contact_shadow(px: vec2<i32>, p: vec3<f32>) -> f32 {
    let l = normalize((frame.view * vec4<f32>(-frame.sun_dir.xyz, 0.0)).xyz);
    let step = frame.soft.y / f32(CONTACT_STEPS);
    // Start a little off the surface, jittered per pixel.
    let jitter = f32((px.x & 3) * 4 + (px.y & 3)) / 16.0;
    // Thin bias in proportion to the distance, against self-shadowing.
    let bias = 0.002 * -p.z + 0.01;
    // Once the bias reaches the thickness no sample can pass both tests.
    if (bias >= CONTACT_THICKNESS) { return 1.0; }
    for (var i = 0; i < CONTACT_STEPS; i = i + 1) {
        let s = p + l * (step * (f32(i) + jitter + 0.5));
        let c = frame.proj * vec4<f32>(s, 1.0);
        if (c.w <= 0.0) {
            return 1.0;
        }
        let uv = vec2<f32>(c.x / c.w * 0.5 + 0.5, 0.5 - c.y / c.w * 0.5);
        if (uv.x < 0.0 || uv.y < 0.0 || uv.x > 1.0 || uv.y > 1.0) {
            return 1.0;
        }
        let q = view_pos(vec2<i32>(uv * frame.viewport.xy));
        // In front of the ray (nearer the camera), but not by so much that
        // it is a separate object far in front.
        let gap = q.z - s.z;
        if (gap > bias && gap < CONTACT_THICKNESS) {
            // Fade out towards the ray's end so the shadow has no hard tip.
            return f32(i) / f32(CONTACT_STEPS);
        }
    }
    return 1.0;
}

fn occlusion(px: vec2<i32>, p: vec3<f32>) -> f32 {
    // The normal from the neighbour on each axis whose depth is closer, so
    // silhouettes do not bend it. At the image's edges the outer neighbour
    // is the pixel itself (view_pos clamps), so the inner one is used: a
    // zero difference would make the normal NaN, and backends write NaN
    // to the AO target differently.
    let r = view_pos(px + vec2<i32>(1, 0)) - p;
    let l = p - view_pos(px - vec2<i32>(1, 0));
    let d = view_pos(px + vec2<i32>(0, 1)) - p;
    let u = p - view_pos(px - vec2<i32>(0, 1));
    var dx = r;
    if (dot(r, r) <= 0.0 || (dot(l, l) > 0.0 && abs(l.z) < abs(r.z))) {
        dx = l;
    }
    var dy = d;
    if (dot(d, d) <= 0.0 || (dot(u, u) > 0.0 && abs(u.z) < abs(d.z))) {
        dy = u;
    }
    let normal = cross(dy, dx);
    if (dot(normal,normal) <= 0.0) { return 1.0; }
    var n = normalize(normal);
    if (dot(n, -p) < 0.0) {
        n = -n;
    }
    var kernel = array<vec3<f32>, 12>(
        vec3<f32>(0.53, 0.18, 0.29), vec3<f32>(-0.41, 0.33, 0.21), vec3<f32>(0.10, -0.62, 0.35),
        vec3<f32>(-0.23, -0.30, 0.64), vec3<f32>(0.71, -0.22, 0.46), vec3<f32>(-0.66, -0.12, 0.52),
        vec3<f32>(0.15, 0.80, 0.41), vec3<f32>(-0.05, 0.12, 0.95), vec3<f32>(0.32, 0.41, 0.72),
        vec3<f32>(-0.48, 0.61, 0.40), vec3<f32>(0.25, -0.36, 0.18), vec3<f32>(-0.18, -0.71, 0.27));
    let pattern = f32((px.x & 3) * 4 + (px.y & 3)) / 16.0;
    let angle = pattern * 6.2831853;
    let spin = vec3<f32>(cos(angle), sin(angle), 0.0);
    let tv = spin - n * dot(spin, n);
    // tv is short only when n lies along spin, in the xy plane, where n
    // crossed with +y is not.
    var t = normalize(cross(n, vec3<f32>(0.0, 1.0, 0.0)));
    if (length(tv) > 0.1) {
        t = normalize(tv);
    }
    let b = cross(n, t);
    var occluded = 0.0;
    for (var i = 0; i < 12; i = i + 1) {
        let k = kernel[i];
        let s = p + (t * k.x + b * k.y + n * k.z) * frame.ao_settings.x;
        let c = frame.proj * vec4<f32>(s, 1.0);
        if (c.w <= 0.0) {
            continue;
        }
        let uv = vec2<f32>(c.x / c.w * 0.5 + 0.5, 0.5 - c.y / c.w * 0.5);
        // A sample outside the viewport has no occluder. Clamping to
        // the edge repeats a foreground silhouette across the border.
        if (any(uv < vec2<f32>(0.0)) || any(uv >= vec2<f32>(1.0))) { continue; }
        let q = view_pos(vec2<i32>(uv * frame.viewport.xy));
        let range = clamp(frame.ao_settings.x / max(abs(p.z - q.z), 1e-4), 0.0, 1.0);
        if (q.z >= s.z + frame.ao_settings.z) {
            occluded = occluded + range;
        }
    }
    let ao = 1.0 - occluded / 12.0;
    return clamp(1.0 - (1.0 - ao * ao) * frame.ao_settings.y, 0.0, 1.0);
}
