// Resolve the complete graded scene at output resolution. Luma in alpha
// lets the span search sample a single channel even on HDR inputs.
#include "frame.wgsl"
#include "post_pass.wgsl"
#include "fullscreen.wgsl"
#include "present.wgsl"
#ifdef RCAS
#include "rcas.wgsl"
#endif

@vertex fn vs_main(@builtin(vertex_index) i:u32) -> @builtin(position) vec4<f32> {
    return fullscreen(i,0.0);
}

fn edge_sample(p:vec2<i32>) -> vec4<f32> {
    let last=vec2<i32>(frame.output_size.xy)-vec2<i32>(1);
    return textureLoad(hdr,clamp(p,vec2<i32>(0),last),0);
}

// Follow the boundary between two rows. The signed luma change
// identifies which side of the edge the endpoint belongs to.
fn edge_span(origin:vec2<f32>, along:vec2<f32>, middle:f32, limit:f32) -> vec2<f32> {
    var distance=1.0;
    let scale=1.0/vec2<f32>(textureDimensions(hdr));
    for (var i=0; i<7; i=i+1) {
        let p=clamp(origin+along*distance,vec2<f32>(0.5),frame.output_size.xy-0.5);
        let delta=textureSampleLevel(hdr,post_sampler,p*scale,0.0).a-middle;
        if abs(delta)>=limit {return vec2<f32>(distance,delta);}
        distance+=select(1.0,2.0,i>=3);
    }
    return vec2<f32>(distance,0.0);
}

fn edge_resolve(p:vec2<i32>) -> vec3<f32> {
    let x=vec2<i32>(1,0);
    let y=vec2<i32>(0,1);
    let c=edge_sample(p);
    let l=edge_sample(p-x);
    let r=edge_sample(p+x);
    let u=edge_sample(p-y);
    let d=edge_sample(p+y);
    let high=max(c.a,max(max(l.a,r.a),max(u.a,d.a)));
    let low=min(c.a,min(min(l.a,r.a),min(u.a,d.a)));
    let contrast=high-low;
    if contrast<max(0.037,0.098*high) {return c.rgb;}

    let ul=edge_sample(p-x-y).a;
    let ur=edge_sample(p+x-y).a;
    let dl=edge_sample(p-x+y).a;
    let dr=edge_sample(p+x+y).a;
    let horizontal=abs(ul+dl-2.0*l.a)+abs(ur+dr-2.0*r.a)+2.0*abs(u.a+d.a-2.0*c.a);
    let vertical=abs(ul+ur-2.0*u.a)+abs(dl+dr-2.0*d.a)+2.0*abs(l.a+r.a-2.0*c.a);
    let flat=horizontal>=vertical;
    let minus=select(l,u,flat);
    let plus=select(r,d,flat);
    let positive=abs(plus.a-c.a)>abs(minus.a-c.a);
    let other=select(minus,plus,positive);
    let normal=select(vec2<f32>(x),vec2<f32>(y),flat)*select(-1.0,1.0,positive);
    let middle=(c.a+other.a)*0.5;
    let threshold=max(0.016,abs(c.a-other.a)*0.25);
    let start=vec2<f32>(p)+0.5+normal*0.5;
    let a=edge_span(start,normal.yx,middle,threshold);
    let b=edge_span(start,-normal.yx,middle,threshold);
    let near=select(a,b,b.x<a.x);
    var amount=0.0;
    if (c.a-middle)*near.y<0.0 {
        amount=0.5-near.x/(a.x+b.x);
    }
    // Bound the contribution of an isolated strand or highlight. A
    // straight, axis-aligned step should stay sharp even at high contrast.
    let surround=(2.0*(l.a+r.a+u.a+d.a)+ul+ur+dl+dr)/12.0;
    let subpixel=smoothstep(0.34,0.92,abs(surround-c.a)/contrast);
    amount=max(amount,0.29*subpixel);
    return mix(c.rgb,other.rgb,amount);
}

@fragment fn fs_main(@builtin(position) pos:vec4<f32>) -> @location(0) vec4<f32> {
#ifdef RCAS
    let p=vec2<i32>(pos.xy);
    var c=edge_sample(p).rgb;
#ifdef SPATIAL_AA
    if frame.temporal_weight<=0.0 { c=edge_resolve(p); }
#endif
    let x=vec2<i32>(1,0);
    let y=vec2<i32>(0,1);
    let sharp=rcas(sqrt(c),sqrt(edge_sample(p-x).rgb),sqrt(edge_sample(p+x).rgb),
                   sqrt(edge_sample(p-y).rgb),sqrt(edge_sample(p+y).rgb));
    return present_scene(pos.xy,sharp*sharp);
#else
#ifdef TEMPORAL
    if frame.temporal_weight>0.0 {
        // Restore some detail lost to history resampling. Keep the
        // sharpening out of the history loop to avoid ringing over time.
        let p=vec2<i32>(pos.xy);
        let x=vec2<i32>(1,0);
        let y=vec2<i32>(0,1);
        let c=edge_sample(p).rgb;
        let a=edge_sample(p-x).rgb;
        let b=edge_sample(p+x).rgb;
        let u=edge_sample(p-y).rgb;
        let d=edge_sample(p+y).rgb;
        let sharp=c+0.16*(c-0.25*(a+b+u+d));
        let lo=min(c,min(min(a,b),min(u,d)));
        let hi=max(c,max(max(a,b),max(u,d)));
        return present_scene(pos.xy,clamp(sharp,lo,hi));
    }
#endif
    return present_scene(pos.xy,edge_resolve(vec2<i32>(pos.xy)));
#endif
}
