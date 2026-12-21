#include "frame.wgsl"
#include "post_pass.wgsl"
#include "fullscreen.wgsl"

@vertex
fn vs_main(@builtin(vertex_index) i: u32) -> @builtin(position) vec4<f32> {
    return fullscreen(i, 0.0);
}

// A homogeneous mixture with exact combined transmittance. The accumulator
// stores summed optical depth and radiance weighted by optical depth.
@fragment
fn fs_main(@builtin(position) pos: vec4<f32>) -> @location(0) vec4<f32> {
    let accum = textureLoad(hdr, vec2<i32>(pos.xy), 0);
    return vec4<f32>(accum.rgb / max(accum.a, 0.00001), 1.0 - exp(-accum.a));
}
