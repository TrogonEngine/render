// The fog and clouds between an opening and what it shows (portals.go). An
// ordinary view gets them with its tone mapping, which this one never has.
#include "frame.wgsl"
#include "post_pass.wgsl"
#include "fullscreen.wgsl"
#include "weather_fog.wgsl"

@vertex
fn vs_main(@builtin(vertex_index) i: u32) -> @builtin(position) vec4<f32> {
    return fullscreen(i, 0.0);
}

@fragment
fn fs_main(@builtin(position) pos: vec4<f32>) -> @location(0) vec4<f32> {
    let uv = pos.xy * frame.viewport.zw;
    let jitter = fog_jitter(uv);
    let all = atmosphere(uv, textureLoad(fog_depth, vec2<i32>(pos.xy), 0), jitter);
    // Depth 1 is the opening. The outer view adds the air in front of it.
    let before = atmosphere(uv, 1.0, jitter);
    let through = clamp(all.w / max(before.w, 1e-4), 0.0, 1.0);
    let glow = max(all.rgb - before.rgb, vec3<f32>(0.0)) / max(before.w, 1e-4);
    return vec4<f32>(glow, 1.0 - through);
}
