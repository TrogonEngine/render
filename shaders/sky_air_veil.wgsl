// The air in front of the opaque scene (god3.sky_air_veil). The sky already
// has its own.
#include "frame.wgsl"
#include "sky_air.wgsl"
#include "sky_air_depth.wgsl"
#include "fullscreen.wgsl"

@vertex
fn vs_main(@builtin(vertex_index) i: u32) -> @builtin(position) vec4<f32> {
    return fullscreen(i, 0.0);
}

@fragment
fn fs_main(@builtin(position) pos: vec4<f32>) -> @location(0) vec4<f32> {
    let depth = textureLoad(air_depth, vec2<i32>(pos.xy), 0);
    if (depth <= 0.0) { return vec4<f32>(0.0); }
    let uv = pos.xy * frame.viewport.zw;
    let at = frame.inv_view_proj * vec4<f32>(uv.x * 2.0 - 1.0, 1.0 - uv.y * 2.0, depth, 1.0);
    let ray = at.xyz / at.w - frame.camera_pos.xyz;
    let d = length(ray);
    let veil = air_veil(uv, ray / max(d, 1e-6), d);
    return vec4<f32>(veil.rgb * frame.env.x, veil.a);
}
