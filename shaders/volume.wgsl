// Integrate one ray for every second scene texel along each axis.
#include "frame.wgsl"
#include "post_pass.wgsl"
#include "fullscreen.wgsl"
#include "weather_fog.wgsl"

@vertex
fn vs_main(@builtin(vertex_index) i: u32) -> @builtin(position) vec4<f32> {
    return fullscreen(i,0.0);
}

@fragment
fn fs_main(@builtin(position) pos: vec4<f32>) -> @location(0) vec4<f32> {
    let pixel = vec2<i32>(pos.xy)*2;
    return atmosphere((vec2<f32>(pixel)+0.5)*frame.viewport.zw, textureLoad(fog_depth,pixel,0));
}
