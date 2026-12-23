#include "daylight.wgsl"
#include "weather_noise.wgsl"

// The sky and water see the same upper cloud layer. The angular footprint
// is much wider for a pixel containing several different wave normals.
// Blend each unresolved octave toward its mean before thresholding.
fn sky_radiance(origin: vec2<f32>, ray: vec3<f32>, mu: f32, footprint: f32) -> vec3<f32> {
    let h = max(ray.y,0.0);
    let elevation = 1.0-exp(-4.1*h);
    let night = frame.horizon.w;
    let gradient = mix(elevation,smoothstep(0.0,0.65,h),0.16+0.84*night);
    let clear = mix(daylight_horizon(mu),frame.zenith.rgb,gradient);
    let layer = frame.cloud_layer;
    if (layer.z<=0.0 || layer.w<=0.0 || h<=0.025) { return clear; }
    let scale = 2.55/(h+0.065);
    let projected = vec2<f32>(ray.x+0.29*ray.z,ray.z-0.29*ray.x)*scale;
    let uvw = projected+(origin+frame.cloud_flow.xy)*frame.cloud_flow.z;
    let q = vec3<f32>(uvw.x,0.42,uvw.y);
    let span = footprint*scale/(h+0.065);
    let weight = vec3<f32>(1.0)-smoothstep(vec3<f32>(0.26),vec3<f32>(1.25),span*vec3<f32>(1.0,3.0,9.0));
    var density = 0.5;
    if weight.x>0.0 {
        let base = fog_noise3(q)-0.5;
        density += 0.45*weight.x*base;
        // Shear the fine strands across the broader billows. The integer
        // frequency ratios preserve the cloud field's world-space wrap.
        let warp = vec3<f32>(base*1.3,0.0,-base*0.65);
        if weight.y>0.0 { density += 0.31*weight.y*(fog_noise3(q*3.0+warp)-0.5); }
        if weight.z>0.0 {
            let filaments = fog_noise3(q*vec3<f32>(6.0,9.0,11.0)+warp*3.0)-0.5;
            density += 0.18*weight.z*filaments;
            density += 0.10*(1.0-smoothstep(0.26,1.25,span*21.0))*(fog_noise3(q*21.0+warp*7.0+filaments)-0.5);
        }
    }
    let edge = 0.70-0.71*layer.w;
    let cover = smoothstep(edge,edge+0.235,density)*smoothstep(0.025,0.21,h);
    let optical = 1.0-exp(-layer.z*layer.y*3.4);
    let skylight = mix(frame.horizon.rgb,frame.zenith.rgb,0.38);
    let glow = frame.sun_color.rgb*vec3<f32>(0.65,0.62,0.58)*(0.71+0.29*mu*mu);
    return mix(clear,skylight+glow,cover*optical);
}
