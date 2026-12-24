// A sky of three colours without the capture (god3.sky_plain), as sky in
// env.wgsl has it.
#include "frame.wgsl"
#include "fullscreen.wgsl"

@vertex
fn vs_main(@builtin(vertex_index) i: u32) -> @builtin(position) vec4<f32> {
    return fullscreen(i, 0.0);
}

@fragment
fn fs_main(@builtin(position) pos: vec4<f32>) -> @location(0) vec4<f32> {
    let uv = pos.xy * frame.viewport.zw;
    let near = frame.inv_proj * vec4<f32>(uv.x * 2.0 - 1.0, 1.0 - uv.y * 2.0, 1.0, 1.0);
    let h = normalize((vec4<f32>(near.xyz, 0.0) * frame.view).xyz).y;
    var c = mix(frame.horizon.rgb, frame.zenith.rgb, sqrt(max(h, 0.0)));
    if (h < 0.0) { c = mix(frame.horizon.rgb, frame.sky_ground.rgb, sqrt(min(-h * 4.0, 1.0))); }
    return vec4<f32>(c * frame.env.x, 1.0);
}
