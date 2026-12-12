// The sky (god3.sky): the environment drawn where nothing else was, at
// reverse-Z depth 0.
#include "frame.wgsl"
#include "lit_pass.wgsl"
#include "fullscreen.wgsl"

@vertex
fn vs_main(@builtin(vertex_index) i: u32) -> @builtin(position) vec4<f32> {
    return fullscreen(i, 0.0);
}

@fragment
fn fs_main(@builtin(position) pos: vec4<f32>) -> @location(0) vec4<f32> {
    let uv = pos.xy * frame.viewport.zw;
    let near = frame.inv_view_proj * vec4<f32>(uv.x * 2.0 - 1.0, 1.0 - uv.y * 2.0, 1.0, 1.0);
    let dir = normalize(near.xyz / near.w - frame.camera_pos.xyz);
    let c = textureSampleLevel(env_specular, clamp_sampler, dir, 0, 0.0).rgb;
    return vec4<f32>(c * frame.env.x, 1.0);
}
