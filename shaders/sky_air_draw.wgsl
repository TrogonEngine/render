// The physically based sky behind the scene (god3.sky_air).
#include "frame.wgsl"
#include "sky_air.wgsl"
#include "stars.wgsl"
#include "weather_noise.wgsl"
#include "fullscreen.wgsl"

@vertex
fn vs_main(@builtin(vertex_index) i: u32) -> @builtin(position) vec4<f32> {
    return fullscreen(i, 0.0);
}

// The disc of a light, darker to its edge as the sun is, seen through the
// air. A real one is thousands of times brighter than its sky, more than
// bloom needs.
fn disc(dir: vec3<f32>, toward: vec4<f32>, light: vec4<f32>, through: vec3<f32>, pixel: f32) -> vec3<f32> {
    if (light.w <= 0.0) { return vec3<f32>(0.0); }
    // The sine tells such small angles apart, the cosine does not.
    let off = length(cross(dir, toward.xyz));
    if (dot(dir, toward.xyz) <= 0.0 || off > light.w + pixel) { return vec3<f32>(0.0); }
    let edge = 1.0 - smoothstep(light.w - pixel, light.w + pixel, off);
    let x = min(off / light.w, 1.0);
    let limb = mix(vec3<f32>(0.4, 0.5, 0.6), vec3<f32>(1.0), sqrt(1.0 - x * x));
    return light.rgb * through * limb * edge * min(80.0, 1.0 / (light.w * light.w));
}

@fragment
fn fs_main(@builtin(position) pos: vec4<f32>) -> @location(0) vec4<f32> {
    let uv = pos.xy * frame.viewport.zw;
    let near = frame.inv_proj * vec4<f32>(uv.x * 2.0 - 1.0, 1.0 - uv.y * 2.0, 1.0, 1.0);
    let dir = normalize((vec4<f32>(near.xyz / near.w, 0.0) * frame.view).xyz);
    let pixel = max(length(fwidth(dir)) * 0.5, 1e-5);
    var sky = air_sky(dir);
    let h = max(air.eye.w, 0.0);
    let mu = dot(dir, air.eye.xyz);
    var clear = vec3<f32>(1.0);
    if (h < air.shape.y) {
        clear = select(vec3<f32>(0.0), air_sunlight(h, mu, 0.0), air_reach(h, mu).y == 0.0);
    } else {
        clear = air_march(dir, 1e9, 12u, true).through;
    }
    if (max(clear.r, max(clear.g, clear.b)) > 0.0) {
        // Stars drown in a bright sky.
        let glow = dot(sky, vec3<f32>(0.2126, 0.7152, 0.0722)) * 700.0;
        let dark = 1.0 / (1.0 + glow * glow);
        if (dark > 0.002) { sky += starlight(dir) * clear * (0.3 * dark); }
        sky += disc(dir, air.sun, air.sun_light, clear, pixel);
        if (air.moon_light.w > 0.0) {
            // The seas of the moon.
            let rock = 0.55 + fog_noise3(dir * 238.0) * 0.4 + fog_noise3(dir * 598.0) * 0.2;
            sky += disc(dir, air.moon, air.moon_light, clear, pixel) * rock;
        }
    }
    return vec4<f32>(sky * frame.env.x, 1.0);
}
