// The sky (god3.sky): the environment drawn where nothing else was, at
// reverse-Z depth 0.
#include "frame.wgsl"
#include "lit_pass.wgsl"
#include "fullscreen.wgsl"
#include "sky_radiance.wgsl"

// Anchor points on the celestial sphere. A sparse 3D lattice avoids a
// longitude seam and the pinching at the pole of a lat-long star map.
fn starlight(dir: vec3<f32>) -> vec3<f32> {
    let c = cos(frame.zenith.w);
    let s = sin(frame.zenith.w);
    let p = vec3<f32>(dir.x, c*dir.y-s*dir.z, s*dir.y+c*dir.z)*96.0;
    let cell = floor(p);
    let seed = fract(cell * vec3<f32>(0.1031,0.1030,0.0973));
    let h = seed + dot(seed,seed.yzx+33.33);
    let r = fract((h.xxy+h.yxx)*h.zyx);
    let center = 0.17 + 0.66*r;
    let delta = fract(p)-center;
    let brightness = smoothstep(0.74,1.0,fract(dot(r,vec3<f32>(23.7,48.2,87.9))));
    let intensity = brightness * exp(-dot(delta,delta)*158.0);
    return mix(vec3<f32>(0.62,0.78,1.0),vec3<f32>(1.0,0.84,0.67),r.x)*intensity;
}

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
        var sky = sky_radiance(frame.camera_pos.xz,dir,mu,max(frame.viewport.z,frame.viewport.w));
        let night = frame.horizon.w;
        if (night > 0.0 && dir.y > 0.0) {
            sky += starlight(dir) * (night*night*smoothstep(0.02,0.34,dir.y));
        }
        let radius = max(frame.daylight.w,0.001);
        let disc = smoothstep(cos(1.08*radius),cos(0.92*radius),mu);
        let halo = mix(vec3<f32>(2.4,1.15,0.4),vec3<f32>(0.48,0.55,0.74),night);
        var disk_light = vec3<f32>(6.0,4.0,2.0);
        if (night > 0.0 && disc > 0.0) {
            let rock = fog_noise3(dir*238.0)*0.38+fog_noise3(dir*598.0)*0.16;
            let limb = smoothstep(cos(radius),1.0,mu);
            let moon = vec3<f32>(39.0,28.0,18.0)*(0.51+rock+0.29*limb);
            disk_light = mix(disk_light,moon,night);
        }
        sky += frame.sun_color.rgb*(halo*pow(mu,79.0)+disk_light*disc);
        return vec4<f32>(sky*frame.env.x,1.0);
    }
    let near = frame.inv_view_proj * vec4<f32>(uv.x * 2.0 - 1.0, 1.0 - uv.y * 2.0, 1.0, 1.0);
    let dir = normalize(near.xyz / near.w - frame.camera_pos.xyz);
    let c = textureSampleLevel(env_specular, clamp_sampler, dir, 0, 0.0).rgb;
    return vec4<f32>(c * frame.env.x, 1.0);
}
