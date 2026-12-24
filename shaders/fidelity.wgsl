// Convert reverse-Z and stable NDC velocity for native temporal scalers.
// Only FSR uses a perceptual result. The engine keeps display-linear history.
#include "frame.wgsl"
#include "temporal_pass.wgsl"
#include "fullscreen.wgsl"

@vertex fn vs_main(@builtin(vertex_index) i:u32) -> @builtin(position) vec4<f32> {
    return fullscreen(i,0.0);
}

fn surface_z(p:vec2<i32>) -> f32 {
    if frame.motion_active!=0u {
        let tag=textureLoad(taa_motion,p,0).w;
        if tag>0.0 && tag<1.0 {return tag*tag;}
    }
    return textureLoad(taa_depth,p,0);
}

@fragment fn fs_main(@builtin(position) pos:vec4<f32>) -> @location(0) vec4<f32> {
    let p=vec2<i32>(pos.xy);
#ifdef DEPTH
    // Standard finite perspective with far = near * 1e6.
    return vec4<f32>(clamp((1.0-surface_z(p))*1.000001,0.0,1.0),0.0,0.0,1.0);
#else
#ifdef MOTION
    if frame.temporal_weight<=0.0 {return vec4<f32>(0.0);}
    let now=pos.xy*frame.viewport.zw*vec2<f32>(2.0,-2.0)+vec2<f32>(-1.0,1.0)-frame.temporal_jitter.xy;
    let old=frame.temporal_clip*vec4<f32>(now,surface_z(p),1.0);
    var delta=vec2<f32>(0.0);
    if old.w>0.0 {delta=old.xy/old.w-now;}
    if frame.motion_active!=0u {
        let v=textureLoad(taa_motion,p,0);
        if v.w>0.0 {delta=v.xy;}
        if v.w<0.0 {delta=vec2<f32>(0.0);}
    }
    return vec4<f32>(delta*vec2<f32>(0.5,-0.5),0.0,1.0);
#else
    let c=clamp(textureLoad(taa_scene,p,0).rgb,vec3<f32>(0.0),vec3<f32>(1.0));
#ifdef MIDPOINT
    return vec4<f32>(c,1.0);
#else
    let uv=reconstruction_uv(pos.xy*frame.output_size.zw);
    let q=min(vec2<i32>(uv*frame.viewport.xy),vec2<i32>(frame.viewport.xy)-vec2<i32>(1));
    if frame.temporal_upscale==3u {return vec4<f32>(c,sqrt(surface_z(q)));}
    let linear=select(pow((c+0.055)/1.055,vec3<f32>(2.4)),c/12.92,c<=vec3<f32>(0.04045));
    return vec4<f32>(linear,sqrt(surface_z(q)));
#endif
#endif
#endif
}
