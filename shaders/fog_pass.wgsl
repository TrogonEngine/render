// The fog pass (god3.fog): covers the opaque scene and the background by
// the prepass depth. Transparent particles fog themselves.
#include "frame.wgsl"
#include "ao_pass.wgsl"
#include "fullscreen.wgsl"
#include "fog.wgsl"

@vertex
fn vs_main(@builtin(vertex_index) i: u32) -> @builtin(position) vec4<f32> {
    return fullscreen(i, 0.0);
}

@fragment
fn fs_main(@builtin(position) pos: vec4<f32>) -> @location(0) vec4<f32> {
    let depth = textureLoad(scene_depth, vec2<i32>(pos.xy), 0);
    let uv = pos.xy * frame.viewport.zw;
    // Depth 0 is infinitely far: aim at a near point, and stop at 100 km.
    let at = frame.inv_view_proj * vec4<f32>(uv.x * 2.0 - 1.0, 1.0 - uv.y * 2.0, select(1.0, depth, depth > 0.0), 1.0);
    let ray = at.xyz / at.w - frame.camera_pos.xyz;
    let dir = normalize(ray);
    let dist = select(1e5, length(ray), depth > 0.0);
    return vec4<f32>(fog_light(dir), fog_cover(dir, dist));
}
