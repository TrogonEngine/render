// Copies the view distance of the opaque scene out of its depth, for soft
// particles: the particle passes test against the depth buffer and cannot
// read it at the same time.
#include "frame.wgsl"
#include "ao_pass.wgsl"
#include "fullscreen.wgsl"

@vertex
fn vs_main(@builtin(vertex_index) i: u32) -> @builtin(position) vec4<f32> {
    return fullscreen(i, 0.0);
}

@fragment
fn fs_main(@builtin(position) pos: vec4<f32>) -> @location(0) vec4<f32> {
    let depth = textureLoad(scene_depth, vec2<i32>(pos.xy), 0);
    if (depth <= 0.0) {
        return vec4<f32>(65504.0); // nothing drawn: the sky, past any particle
    }
    let ndc = vec2<f32>(pos.x * frame.viewport.z * 2.0 - 1.0, 1.0 - pos.y * frame.viewport.w * 2.0);
    let p = frame.inv_proj * vec4<f32>(ndc, depth, 1.0);
    return vec4<f32>(min(-p.z / p.w, 65504.0));
}
