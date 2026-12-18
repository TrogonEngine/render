// The sky (god3.sky): the environment drawn where nothing else was, at
// reverse-Z depth 0.
#include "frame.wgsl"
#include "lit_pass.wgsl"
#include "fullscreen.wgsl"
#include "daylight.wgsl"
#include "weather_noise.wgsl"

@vertex
fn vs_main(@builtin(vertex_index) i: u32) -> @builtin(position) vec4<f32> {
    return fullscreen(i, 0.0);
}

@fragment
fn fs_main(@builtin(position) pos: vec4<f32>) -> @location(0) vec4<f32> {
    let uv = pos.xy * frame.viewport.zw;
    if (frame.daylight.w > 0.0) {
        let near = frame.inv_proj * vec4<f32>(uv.x * 2.0 - 1.0, 1.0 - uv.y * 2.0, 1.0, 1.0);
        let dir = normalize((vec4<f32>(near.xyz,0.0)*frame.view).xyz);
        let mu = clamp(dot(dir,-frame.sun_dir.xyz),0.0,1.0);
        var sky = mix(daylight_horizon(mu),frame.zenith.rgb,smoothstep(0.0,0.65,dir.y));
        // Thin high clouds above the depth-tested volume. The shared flow
        // keeps their position continuous across floating origin changes.
        if (frame.cloud_layer.z > 0.0 && dir.y > 0.03) {
            let uvw = dir.xz * (3.2/(dir.y+0.05))+(frame.camera_pos.xz+frame.cloud_flow.xy)*frame.cloud_flow.z;
            let q = vec3<f32>(uvw.x,0.42,uvw.y);
            let f = 0.60*fog_noise3(q)+0.27*fog_noise3(q*3.0)+0.13*fog_noise3(q*9.0);
            let edge = 0.75-frame.cloud_layer.w;
            let cover = smoothstep(edge,edge+0.27,f)*smoothstep(0.03,0.29,dir.y);
            sky = mix(sky,frame.sun_color.rgb*vec3<f32>(1.45,1.35,1.15),0.64*cover);
        }
        let radius = max(frame.daylight.w,0.001);
        let disc = smoothstep(cos(1.08*radius),cos(0.92*radius),mu);
        sky += frame.sun_color.rgb*(vec3<f32>(2.4,1.15,0.4)*pow(mu,79.0)+vec3<f32>(6.0,4.0,2.0)*disc);
        return vec4<f32>(sky*frame.env.x,1.0);
    }
    let near = frame.inv_view_proj * vec4<f32>(uv.x * 2.0 - 1.0, 1.0 - uv.y * 2.0, 1.0, 1.0);
    let dir = normalize(near.xyz / near.w - frame.camera_pos.xyz);
    let c = textureSampleLevel(env_specular, clamp_sampler, dir, 0, 0.0).rgb;
    return vec4<f32>(c * frame.env.x, 1.0);
}
