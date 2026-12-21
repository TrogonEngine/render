// Resolve the complete scene before overlays. History is display-linear
// RGB with sqrt(reverse-Z) in alpha to preserve distant depth in FP16.
#include "frame.wgsl"
#include "temporal_pass.wgsl"
#include "fullscreen.wgsl"
#include "reproject.wgsl"

@vertex fn vs_main(@builtin(vertex_index) i:u32) -> @builtin(position) vec4<f32> {
    return fullscreen(i,0.0);
}

fn to_ycocg(c:vec3<f32>) -> vec3<f32> {
    let rb = 0.5*(c.r+c.b);
    return vec3<f32>(0.5*(rb+c.g),0.5*(c.r-c.b),0.5*(c.g-rb));
}

fn from_ycocg(c:vec3<f32>) -> vec3<f32> {
    return vec3<f32>(c.x+c.y-c.z,c.x+c.z,c.x-c.y-c.z);
}

fn scene_z(p:vec2<i32>) -> f32 {
    let q = reconstruction_uv((vec2<f32>(p)+0.5)*frame.output_size.zw)*frame.viewport.xy;
    let pixel = min(vec2<i32>(q),vec2<i32>(frame.viewport.xy)-vec2<i32>(1));
    if frame.motion_active!=0u {
        let tag = textureLoad(taa_motion,pixel,0).w;
        if tag>0.0 && tag<1.0 {return tag*tag;}
    }
    return textureLoad(taa_depth,pixel,0);
}

// Where motion exposes new surfaces, reconstruct the centred sample from
// this frame alone. Leaving the raw jitter here makes moving silhouettes
// crawl, particularly on objects moving independently of the camera.
fn recenter(p:vec2<i32>, last:vec2<i32>, c:vec4<f32>) -> vec4<f32> {
    if frame.temporal_upscale!=0u { return c; }
    let offset = frame.temporal_jitter.xy*vec2<f32>(0.5,-0.5)*frame.output_size.xy;
    let q = clamp(p+vec2<i32>(sign(offset)),vec2<i32>(0),last);
    let f = abs(offset);
    let x = textureLoad(taa_scene,vec2<i32>(q.x,p.y),0).rgb;
    let y = textureLoad(taa_scene,vec2<i32>(p.x,q.y),0).rgb;
    let xy = textureLoad(taa_scene,q,0).rgb;
    return vec4<f32>(mix(mix(c.rgb,x,f.x),mix(y,xy,f.x),f.y),c.a);
}

@fragment fn fs_main(@builtin(position) pos:vec4<f32>) -> @location(0) vec4<f32> {
    let p = vec2<i32>(pos.xy);
    let last = vec2<i32>(frame.output_size.xy)-vec2<i32>(1);
    let rgb = textureLoad(taa_scene,p,0).rgb;
    let depth = scene_z(p);
    let current = vec4<f32>(rgb,sqrt(depth));
    if frame.temporal_weight<=0.0 {return current;}

    let uv = pos.xy*frame.output_size.zw;
    let ndc = previous_ndc(uv,depth);
    if any(abs(ndc.xy)>vec2<f32>(1.0)) || ndc.z<0.0 || ndc.z>1.0 {return recenter(p,last,current);}
    let prev = (ndc.xy*vec2<f32>(0.5,-0.5)+0.5)*frame.output_size.xy;
    let motion = length(prev-pos.xy);
    let base = vec2<i32>(floor(prev-0.5));
    let f = fract(prev-0.5);

    // Gather history manually. Reject occluded taps before interpolating
    // to prevent background trails around thin foreground silhouettes.
    var accum = vec3<f32>(0.0);
    var total = 0.0;
    var mismatch = vec3<f32>(0.0);
    var missed = 0.0;
    for (var i=0;i<4;i=i+1) {
        let offset = vec2<i32>(i & 1,i >> 1);
        let q = base+offset;
        if any(q<vec2<i32>(0)) || any(q>last) {continue;}
        let w = select(1.0-f,f,offset==vec2<i32>(1));
        let k = w.x*w.y;
        if k<0.00001 {continue;}
        let tap = textureLoad(taa_previous,q,0);
        let z = tap.a*tap.a;
        let error = abs(z-ndc.z)/max(1e-8,max(z,ndc.z));
        let agreement = 1.0-smoothstep(0.012,0.06,error);
        accum += tap.rgb*(k*agreement);
        total += k*agreement;
        mismatch += tap.rgb*(k*(1.0-agreement));
        missed += k*(1.0-agreement);
    }
    // On a stationary camera an edge may alternate foreground and sky
    // solely due to projection jitter. Accept that coverage change only
    // at an actual depth edge. Newly exposed interiors use current RGB.
    if total<0.01 {
        if motion>0.25 || missed<0.5 {return recenter(p,last,current);}
        let x = vec2<i32>(1,0);
        let y = vec2<i32>(0,1);
        let z = vec4<f32>(scene_z(max(p-x,vec2<i32>(0))),scene_z(min(p+x,last)),
                          scene_z(max(p-y,vec2<i32>(0))),scene_z(min(p+y,last)));
        if all(abs(z-vec4<f32>(depth))<=vec4<f32>(0.06*depth)) {return recenter(p,last,current);}
        accum = mismatch;
        total = missed;
    }

    // Clip in luminance and chroma so a newly revealed surface cannot
    // inherit a colour outside its current 3x3 neighbourhood.
    let center = to_ycocg(rgb);
    var lo = center;
    var hi = center;
    var sum = center;
    var squares = center*center;
    for (var i=0;i<9;i=i+1) {
        if i==4 {continue;}
        let q = clamp(p+vec2<i32>(i%3-1,i/3-1),vec2<i32>(0),last);
        let c = to_ycocg(textureLoad(taa_scene,q,0).rgb);
        lo = min(lo,c);
        hi = max(hi,c);
        sum += c;
        squares += c*c;
    }
    let mean = sum/9.0;
    let sigma = sqrt(max(squares/9.0-mean*mean,vec3<f32>(0.0)));
    let moving = smoothstep(0.25,5.0,motion);
    let width = sigma*mix(1.65,1.1,moving)+0.002;
    let history = to_ycocg(accum/total);
    let bounded = clamp(history,max(lo,mean-width),min(hi,mean+width));
    let delta = abs(history-center);
    let change = max(delta.x,1.5*max(delta.y,delta.z));
    // A moving light, reflection or emissive texture can change without
    // moving the receiver. At a boundary, variance clipping alone permits
    // either colour. Compare neighbourhoods to distinguish a real change
    // from alternating samples of a stable texture edge.
    if motion<0.25 && change>0.10 {
        var continuous = true;
        var prior_mean = history;
        for (var i=0;i<9;i=i+1) {
            if i==4 {continue;}
            let q = clamp(p+vec2<i32>(i%3-1,i/3-1),vec2<i32>(0),last);
            let past = textureLoad(taa_previous,q,0);
            // Keep jittered coverage at silhouettes on either frame.
            if i%2==1 {
                let tolerance = max(1e-7,depth*0.015);
                continuous = continuous && abs(scene_z(q)-depth)<tolerance
                    && abs(past.a*past.a-ndc.z)<tolerance;
            }
            prior_mean += to_ycocg(past.rgb);
        }
        let shift = prior_mean/9.0-mean;
        if continuous && dot(shift,history-center) > 0.25*dot(delta,delta) {return current;}
    }
    // Reduce reliance on camera motion for animated surfaces, wind and
    // particles whose previous position is not described by scene depth.
    let reactive = smoothstep(0.025,0.18+sigma.x,change);
    let trust = 1.0-reactive*mix(0.035,0.88,moving);
    if trust<0.2 {return recenter(p,last,current);}
    var weight = frame.temporal_weight*trust*min(1.0,2.0*total);
    if frame.temporal_upscale!=0u {
        // An output pixel near a source texel centre has a reliable new
        // observation. At a corner, favor the reprojected estimate.
        let offset = fract(reconstruction_uv(uv)*frame.viewport.xy)-0.5;
        let confidence = 2.5*exp2(-8.0*dot(offset,offset));
        let temporal = frame.temporal_weight;
        let blend = temporal/(temporal+confidence*(1.0-temporal));
        weight = blend*trust*min(1.0,2.0*total);
    }
    let result = mix(rgb,from_ycocg(bounded),weight);
    return vec4<f32>(clamp(result,vec3<f32>(0.0),vec3<f32>(1.0)),current.a);
}
