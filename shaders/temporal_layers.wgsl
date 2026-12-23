// Each sorted pane keeps its signed display-linear contribution and the
// square root of its own reverse depth. The shared motion texture is only
// used by shutter blur and consumers that accept one vector per pixel.
#include "frame.wgsl"
#include "post_pass.wgsl"
#include "fullscreen.wgsl"

@vertex fn vs_main(@builtin(vertex_index) i: u32) -> @builtin(position) vec4<f32> {
    return fullscreen(i, 0.0);
}

fn raster(p:vec2<i32>) -> vec2<i32> {
    let uv = reconstruction_uv((vec2<f32>(p)+0.5)*frame.output_size.zw);
    return min(vec2<i32>(uv*frame.viewport.xy),vec2<i32>(frame.viewport.xy)-vec2<i32>(1));
}

// Optical depths are additive. This also handles a rear group with
// several overlapping draws and does not require another blend state.
fn pane(p:vec2<i32>,q:vec2<i32>) -> vec3<f32> {
    let transmittance = exp(-textureLoad(air_buffer,q,0).z);
    return textureLoad(hdr,p,0).rgb - textureLoad(bloom,p,0).rgb * transmittance;
}

@fragment fn fs_main(@builtin(position) pos: vec4<f32>) -> @location(0) vec4<f32> {
    let p=vec2<i32>(pos.xy);
#ifdef MERGE_MOTION
    var v=textureLoad(hdr,p,0);
    var sum=textureLoad(bloom,p,0);
#ifdef DUAL
    let rear=textureLoad(air_buffer,p,0);
    if v.w==0.0 {v=rear;}
    sum+=textureLoad(auto_exposure,p,0);
#endif
    if v.w==0.0 {return textureLoad(prompt,p,0);}
    if v.w<0.0 {return vec4<f32>(0.0,0.0,0.0,-1.0);}
    if sum.a>0.0 {return vec4<f32>(sum.xy/sum.a,v.zw);}
    return v;
#else
    let q=raster(p);
#ifdef COMPOSE
    var scene=textureLoad(hdr,p,0);
#ifdef DUAL
    let rear=textureLoad(air_buffer,p,0);
    let t=exp(-textureLoad(auto_exposure,q,0).z);
    scene=vec4<f32>(rear.rgb + scene.rgb*t,select(scene.a,rear.a,rear.a>0.0));
#endif
    let front=textureLoad(bloom,p,0);
    let transmittance=exp(-textureLoad(prompt,q,0).z);
    let color=front.rgb + scene.rgb*transmittance;
    return vec4<f32>(clamp(color,vec3<f32>(0.0),vec3<f32>(1.0)),select(scene.a,front.a,front.a>0.0));
#else
    let v=textureLoad(prompt,q,0);
    let current=vec4<f32>(pane(p,q),abs(v.w));
#ifdef RESET_LAYER
    return current;
#else
    if frame.temporal_weight<=0.0 || v.w<=0.0 || v.z<=0.0 || v.z>1.0 {return current;}
    let previous=pos.xy+v.xy*frame.output_size.xy*vec2<f32>(0.5,-0.5)-0.5;
    let base=vec2<i32>(floor(previous));
    let phase=fract(previous);
    let last=vec2<i32>(frame.output_size.xy)-vec2<i32>(1);
    var sum=vec3<f32>(0.0);
    var total=0.0;
    // Reject each mismatched depth before interpolating history. Never
    // transfer an exposed rear pane's colour to a new foreground pane.
    for (var i=0;i<4;i=i+1) {
        let step=vec2<i32>(i&1,i>>1);
        let at=base+step;
        if any(at<vec2<i32>(0)) || any(at>last) {continue;}
        let tap=textureLoad(auto_exposure,at,0);
        let error=abs(tap.a*tap.a-v.z)/max(v.z,1e-8);
        let w=select(1.0-phase,phase,step==vec2<i32>(1));
        let weight=w.x*w.y*(1.0-smoothstep(0.012,0.06,error));
        sum+=tap.rgb*weight;
        total+=weight;
    }
    if total<0.01 {return current;}
    // Limit reuse to the current range of this pane. The other pane
    // and the opaque surface may both be moving in different directions.
    var lo=current.rgb;
    var hi=current.rgb;
    for (var i=0;i<9;i=i+1) {
        if i==4 {continue;}
        let at=clamp(p+vec2<i32>(i%3-1,i/3-1),vec2<i32>(0),last);
        let pixel=raster(at);
        let depth=textureLoad(prompt,pixel,0).w;
        if abs(depth-v.w)>v.w*0.03 {continue;}
        let c=pane(at,pixel);
        lo=min(lo,c);
        hi=max(hi,c);
    }
    let history=clamp(sum/total,lo,hi);
    let delta=abs(current.rgb-history);
    let change=max(delta.r,max(delta.g,delta.b));
    let trust=1.0-smoothstep(0.06,0.35,change);
    return vec4<f32>(mix(current.rgb,history,frame.temporal_weight*total*trust),current.a);
#endif
#endif
#endif
}
