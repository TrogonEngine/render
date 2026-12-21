// Stable current UV and reverse depth to previous NDC. Negative Z
// means a newly visible part or a point behind the previous camera.
fn previous_ndc(uv:vec2<f32>,depth:f32) -> vec3<f32> {
    let now=vec2<f32>(uv.x*2.0-1.0,1.0-uv.y*2.0);
    if frame.motion_active!=0u {
        let q=min(vec2<i32>(reconstruction_uv(uv)*frame.viewport.xy),vec2<i32>(frame.viewport.xy)-vec2<i32>(1));
        let v=textureLoad(taa_motion,q,0);
        if v.w<0.0 {return vec3<f32>(-1.0);}
        if v.w>0.0 {return vec3<f32>(now+v.xy,v.z);}
    }
    let old=frame.temporal_clip*vec4<f32>(now,depth,1.0);
    if old.w<=0.0 {return vec3<f32>(-1.0);}
    return old.xyz/old.w;
}
