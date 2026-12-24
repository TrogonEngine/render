// The shadow of painted clouds on a plane at their base: the share of the
// sun's light (b) and the moon's (a) that comes through (god3.cloud_shade).
// The table of the BRDF is in the other two, for the lit pass to read both
// from one picture (lit_pass.wgsl).
// The plane is finest around the camera and reaches to the horizon.
#include "cloud_cover.wgsl"
#include "fullscreen.wgsl"

@vertex
fn vs_main(@builtin(vertex_index) i: u32) -> @builtin(position) vec4<f32> {
    return fullscreen(i, 0.0);
}

fn shade(at: vec2<f32>, dir: vec3<f32>, width: f32) -> f32 {
    if (dir.y <= 0.0) { return 1.0; }
    let slope = dir / max(dir.y, 0.06);
    let lod = clamp(log2(width * clouds.layer.w * 128.0), 0.0, 5.0);
    var depth = 0.0;
    var last = 0.0;
    for (var i = 1; i <= 14; i++) {
        // Most clouds are low in the layer.
        let f = f32(i) / 14.0;
        let next = f * f * clouds.layer.y;
        let h = 0.5 * (last + next);
        let p = vec3<f32>(at.x + slope.x * h, clouds.layer.x + h, at.y + slope.z * h);
        let w = cloud_weather(p.xz);
        depth += cloud_density(p, w, 0.0, lod) * (next - last) * (1.0 + 0.8 * w.rain);
        last = next;
    }
    // Some light comes through any cloud, scattered on the way.
    let tau = depth * clouds.layer.z * length(slope);
    return max(exp(-tau), 0.6 / (1.0 + 0.12 * tau) * smoothstep(0.0, 8.0, tau) * 0.1);
}

@fragment
fn fs_main(@builtin(position) pos: vec4<f32>) -> @location(0) vec4<f32> {
    let c = pos.xy / 512.0 * 2.0 - 1.0;
    let away = 1.0 - abs(c);
    let at = clouds.shade.xy + clouds.sky.w * c / away;
    let width = clouds.sky.w / 256.0 / min(away.x * away.x, away.y * away.y);
    var moon = 1.0;
    if (any(clouds.moon_light.rgb > vec3<f32>(0.0))) { moon = shade(at, clouds.moon_dir.xyz, width); }
    let brdf = textureSampleLevel(cloud_last, cloud_clamp, pos.xy / 512.0, 0.0).rg;
    return vec4<f32>(brdf, shade(at, clouds.sun_dir.xyz, width), moon);
}
