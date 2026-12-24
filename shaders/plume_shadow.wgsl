// The shadows of volumes on the scene, multiplied into the ambient occlusion
// (red) and the sun's contact shadow (green).
#include "frame.wgsl"
#include "ao_pass.wgsl"
#include "plume_pass.wgsl"
#include "plume_sample.wgsl"
#include "fullscreen.wgsl"

@vertex
fn vs_main(@builtin(vertex_index) i: u32) -> @builtin(position) vec4<f32> {
    return fullscreen(i, 0.0);
}

@fragment
fn fs_main(@builtin(position) pos: vec4<f32>) -> @location(0) vec4<f32> {
    let depth = textureLoad(scene_depth, vec2<i32>(pos.xy), 0);
    if (depth <= 0.0) { discard; }
    let uv = pos.xy * frame.viewport.zw;
    let at = frame.inv_view_proj * vec4<f32>(uv.x * 2.0 - 1.0, 1.0 - uv.y * 2.0, depth, 1.0);
    let p = at.xyz / at.w;
    let noise = fract(52.9829189 * fract(dot(pos.xy, vec2<f32>(0.06711056, 0.00583715))));
    var sun = 1.0;
    if (plumes.sun.w > 0.0) { sun = exp(-plume_depth(p, plumes.sun.xyz, 1e6, 24.0, noise)); }
    let sky = mix(1.0, exp(-plume_depth(p, vec3<f32>(0.0, 1.0, 0.0), 1e6, 8.0, noise)), 0.6);
    if (min(sun, sky) > 0.996) { discard; }
    let grain = (noise - 0.5) / 255.0;
    return vec4<f32>(sky + grain, sun + grain, 1.0, 1.0);
}
