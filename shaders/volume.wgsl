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
    let uv = (vec2<f32>(pixel)+0.5)*frame.viewport.zw;
    var jitter = fog_jitter(uv);
    if frame.air_filter.z > 0.0 {
        let q = vec2<i32>(pos.xy) % vec2<i32>(textureDimensions(air_buffer));
        let rank = textureLoad(air_buffer,q,0).r;
        jitter = fract((rank*255.0+0.5)/256.0 + frame.air_filter.y);
    }
    return atmosphere(uv,textureLoad(fog_depth,pixel,0),jitter);
}
