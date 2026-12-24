// An aurora in the view: at half its size (fs_march, god3.aurora) and added
// to the sky (fs_draw, god3.aurora_draw).
#include "frame.wgsl"
#include "aurora.wgsl"
#include "cloud_depth.wgsl"
#include "fullscreen.wgsl"

@vertex
fn vs_main(@builtin(vertex_index) i: u32) -> @builtin(position) vec4<f32> {
    return fullscreen(i, 0.0);
}

@fragment
fn fs_march(@builtin(position) pos: vec4<f32>) -> @location(0) vec4<f32> {
    let uv = pos.xy * 2.0 * frame.viewport.zw;
    let near = frame.inv_proj * vec4<f32>(uv.x * 2.0 - 1.0, 1.0 - uv.y * 2.0, 1.0, 1.0);
    return vec4<f32>(aurora_light(normalize((vec4<f32>(near.xyz, 0.0) * frame.view).xyz)), 0.0);
}

@fragment
fn fs_draw(@builtin(position) pos: vec4<f32>) -> @location(0) vec4<f32> {
    if (textureLoad(cloud_depth, vec2<i32>(pos.xy), 0) > 0.0) { return vec4<f32>(0.0); }
    let uv = pos.xy * 0.5 / vec2<f32>(textureDimensions(aurora_view));
    return vec4<f32>(textureSampleLevel(aurora_view, aurora_clamp, uv, 0.0).rgb, 0.0);
}
