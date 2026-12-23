#include "frame.wgsl"
#include "post_pass.wgsl"
#include "fullscreen.wgsl"

@vertex
fn vs_main(@builtin(vertex_index) i: u32) -> @builtin(position) vec4<f32> {
    return fullscreen(i, 0.0);
}

@fragment
fn fs_main(@builtin(position) pos: vec4<f32>) -> @location(0) vec4<f32> {
    let pixel = vec2<i32>(pos.xy);
    let base = textureLoad(hdr,pixel,0);
    let sum = textureLoad(bloom,pixel,0);
    if sum.a > 0.0 && base.w > 0.0 {
        return vec4<f32>(sum.xy/sum.a,base.zw);
    }
    return base;
}
