#include "frame.wgsl"
#include "temporal_pass.wgsl"
#include "fullscreen.wgsl"
#include "reproject.wgsl"
#include "srgb.wgsl"

@vertex fn vs_main(@builtin(vertex_index) i:u32) -> @builtin(position) vec4<f32> {
    return fullscreen(i,0.0);
}

fn in_view(p:vec2<f32>) -> bool {
    return all(p>=vec2<f32>(0.0)) && all(p<frame.output_size.xy);
}

fn history_pixel(p:vec2<i32>,previous:bool) -> vec4<f32> {
    if previous {return textureLoad(taa_previous,p,0);}
    return textureLoad(taa_scene,p,0);
}

// Bilinear samples with inconsistent depths removed before normalizing.
fn gather_color(at:vec2<f32>,z:f32,previous:bool) -> vec4<f32> {
    let base=vec2<i32>(floor(at-0.5));
    let f=fract(at-0.5);
    var sum=vec4<f32>(0.0);
    for (var i=0;i<4;i=i+1) {
        let offset=vec2<i32>(i&1,i>>1);
        let p=base+offset;
        if !in_view(vec2<f32>(p)) {continue;}
        let sample=history_pixel(p,previous);
        let d=sample.a*sample.a;
        let error=abs(d-z)/max(max(d,z),1e-8);
        let w=select(1.0-f,f,offset==vec2<i32>(1));
        sum+=vec4<f32>(sample.rgb,1.0)*w.x*w.y*(1.0-smoothstep(0.015,0.065,error));
    }
    return sum;
}

@fragment fn fs_main(@builtin(position) pos:vec4<f32>) -> @location(0) vec4<f32> {
    // Invert the half-step warp by fixed-point iteration. Previous
    // coordinates are evaluated at the estimated current endpoint.
    var endpoint=pos.xy;
    let fallback=vec4<f32>(srgb(history_pixel(vec2<i32>(pos.xy),false).rgb),1.0);
    for(var i=0;i<3;i=i+1) {
        if !in_view(endpoint) {return fallback;}
        let a=history_pixel(vec2<i32>(endpoint),false).a;
        let old=previous_ndc(endpoint*frame.output_size.zw,a*a);
        if old.z<0.0 || old.z>1.0 {return fallback;}
        let prior=(old.xy*vec2<f32>(0.5,-0.5)+0.5)*frame.output_size.xy;
        let residual=pos.xy-0.5*(endpoint+prior);
        if dot(residual,residual)<0.0625 {
            let cur=gather_color(endpoint,a*a,false);
            if cur.a<0.01 {return fallback;}
            let c=cur.rgb/cur.a;
            let prev=gather_color(prior,old.z,true);
            let rgb=mix(c,prev.rgb/max(prev.a,0.001),0.5*prev.a);
            return vec4<f32>(srgb(rgb),1.0);
        }
        endpoint+=residual;
    }
    return fallback;
}
