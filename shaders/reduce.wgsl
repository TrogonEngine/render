// One level of a texture made on the GPU (live_texture.go): four taps in
// each output pixel, so that a level of an odd size loses no texel.
#include "reduce_pass.wgsl"
#include "fullscreen.wgsl"

@vertex
fn vs_main(@builtin(vertex_index) i: u32) -> @builtin(position) vec4<f32> {
    return fullscreen(i, 0.0);
}

fn reduce_tap(p: vec2<f32>) -> vec4<f32> {
    return textureSampleLevel(reduce_src, reduce_sampler, clamp(p, vec2<f32>(0.0), reduce.bounds.xy), reduce.bounds.z);
}

@fragment
fn fs_main(@builtin(position) pos: vec4<f32>) -> @location(0) vec4<f32> {
    let at = pos.xy * reduce.scale.xy;
    let q = reduce.scale.zw;
    return 0.25 * (reduce_tap(at - q) + reduce_tap(at + q) +
        reduce_tap(at + vec2<f32>(q.x, -q.y)) + reduce_tap(at + vec2<f32>(-q.x, q.y)));
}
