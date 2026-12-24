// Volumes of hot air, at half the size of the picture: xy how far to move, in
// heights of the picture, z the distance of the air times w, its weight. The
// tone mapper reads the scene there (hot_uv).
#include "frame.wgsl"
#include "post_pass.wgsl"
#include "heat_pass.wgsl"
#include "fullscreen.wgsl"
#include "heat_air.wgsl"

@vertex
fn vs_main(@builtin(vertex_index) i: u32) -> @builtin(position) vec4<f32> {
    return fullscreen(i, 0.0);
}

// heat_density is the share of the volume's heat at a point of its cube, by
// how far inside the surface it is, in metres.
fn heat_density(v: FogVolume, u: vec3<f32>) -> f32 {
    let out = 0.5 - abs(u);
    var inside: f32;
    if (v.size.w < 0.5) {
        let m = out * v.size.xyz;
        inside = min(m.x, min(m.y, m.z));
    } else if (v.size.w < 1.5) {
        inside = (0.5 - length(u)) * min(min(v.size.x, v.size.z), v.size.y);
    } else {
        inside = min(out.y * v.size.y, (0.5 - length(u.xz)) * min(v.size.x, v.size.z));
    }
    if (inside <= 0.0) { return 0.0; }
    return smoothstep(0.0, max(v.look.x, 1e-3), inside) * exp(-v.look.y * (u.y + 0.5) * v.size.y);
}

@fragment
fn fs_main(@builtin(position) pos: vec4<f32>) -> @location(0) vec4<f32> {
    let size = floor((frame.viewport.xy + 1.0) * 0.5);
    let uv = pos.xy / size;
    let pixel = min(vec2<i32>(uv * frame.viewport.xy), vec2<i32>(frame.viewport.xy) - 1);
    let depth = textureLoad(fog_depth, pixel, 0);
    let ndc = vec2<f32>(uv.x * 2.0 - 1.0, 1.0 - uv.y * 2.0);
    // Two points of the ray serve every projection.
    let a = frame.inv_view_proj * vec4<f32>(ndc, 1.0, 1.0);
    let b = frame.inv_view_proj * vec4<f32>(ndc, max(depth, 1e-6), 1.0);
    let from_eye = a.xyz / a.w;
    let ray = b.xyz / b.w - from_eye;
    let forward = -vec3<f32>(frame.view[0].z, frame.view[1].z, frame.view[2].z);
    let near = -(frame.view * vec4<f32>(from_eye, 1.0)).z;
    let per_z = 1.0 / max(dot(normalize(ray), forward), 1e-4);
    let dir = normalize(ray);
    var end = length(ray);
    if (depth <= 0.0) { end = 1e9; }
    let spot = 2.0 / (abs(frame.proj[1][1]) * size.y); // a pixel at a metre
    var shift = vec2<f32>(0.0);
    var sum = vec2<f32>(0.0);
    for (var i = 0u; i < hot.count.x; i = i + 1u) {
        let v = hot.volumes[i];
        let o = (v.inverse * vec4<f32>(from_eye, 1.0)).xyz;
        let d = (v.inverse * vec4<f32>(dir, 0.0)).xyz;
        let safe = select(d, vec3<f32>(1e-9), abs(d) < vec3<f32>(1e-9));
        let t0 = (-0.5 - o) / safe;
        let t1 = (0.5 - o) / safe;
        let lo = min(t0, t1);
        let hi = max(t0, t1);
        let first = max(max(lo.x, max(lo.y, lo.z)), 0.0);
        let last = min(min(hi.x, min(hi.y, hi.z)), end);
        if (first >= last) { continue; }
        let step = (last - first) * 0.25;
        let ripple = 1.0 / v.look.w;
        // Ripples along the way partly undo each other.
        let metres = step / sqrt(1.0 + step / (4.0 * ripple));
        for (var k = 0; k < 4; k = k + 1) {
            let t = first + (f32(k) + 0.5) * step;
            let density = v.fog.w * heat_density(v, o + d * t);
            if (density <= 0.0) { continue; }
            let z = near + t / per_z;
            let world = from_eye + dir * t;
            let bend = heat_ripple(world, v.offset.xyz, ripple, z * spot);
            shift += heat_shift(bend * (2.0 * HEAT_BEND * density * metres));
            sum += vec2<f32>(z, 1.0) * density;
        }
    }
    return vec4<f32>(shift, sum);
}
