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

// Jitter can put a pixel centre on either side of a moving silhouette.
// Follow the near surface on both sides of the edge. The fourth component
// is the second admissible history depth, or -1 on an ordinary surface.
fn silhouette(p:vec2<i32>, last:vec2<i32>, uv:vec2<f32>, depth:f32, old:vec4<f32>) -> vec4<f32> {
    let single = vec4<f32>(old.xyz,-1.0);
    if frame.motion_active==0u || frame.temporal_upscale!=0u {return single;}
    var front = depth;
    var back = depth;
    var nearest = p;
    for (var i=0;i<4;i=i+1) {
        let s = select(-1,1,(i&1)!=0);
        let q = clamp(p+select(vec2<i32>(s,0),vec2<i32>(0,s),i>=2),vec2<i32>(0),last);
        let z = textureLoad(taa_depth,q,0);
        if z>front {
            front = z;
            nearest = q;
        }
        back = min(back,z);
    }
    // A slanted blade or a narrow gap between blades may touch only a
    // corner. On a tracked foreground, look behind the blade without
    // replacing its velocity with a different blade's diagonal sample.
    let empty = front==0.0;
    if empty || (old.w==1.0 && front-back<=0.12*front) {
        for (var i=0;i<4;i=i+1) {
            let q = clamp(p+vec2<i32>(2*(i&1)-1,2*(i>>1)-1),vec2<i32>(0),last);
            let z = textureLoad(taa_depth,q,0);
            back = min(back,z);
            if empty && z>front {
                front = z;
                nearest = q;
            }
        }
    }
    // Ignore slopes, blended layers and untracked or newly visible parts.
    if front-back<=0.12*front {return single;}
    if old.w>0.0 && old.w<1.0 {return single;}
    let v = textureLoad(taa_motion,nearest,0);
    if v.w!=1.0 || v.z<0.0 || v.z>1.0 {return single;}
    // A larger displacement exposes whole pixels behind the moving part.
    // Reuse neither its velocity nor its coverage on those pixels.
    if length(v.xy*frame.output_size.xy*0.5)>2.0 {return single;}
    let now = uv*vec2<f32>(2.0,-2.0)+vec2<f32>(-1.0,1.0);
    let other = select(v.z,back,depth>=0.94*front);
    return vec4<f32>(now+v.xy,old.z,other);
}

fn depth_error(z:f32, edge:vec4<f32>) -> f32 {
    let single = abs(z-edge.z)/max(1e-8,max(z,edge.z));
    if edge.w<0.0 {return single;}
    return min(single,abs(z-edge.w)/max(1e-8,max(z,edge.w)));
}

// Estimate the colour lost to bilinear reprojection from the two outer
// samples along each axis. Only matching layers contribute curvature.
fn outer_color(q:vec2<i32>, last:vec2<i32>, edge:vec4<f32>, center:vec3<f32>) -> vec3<f32> {
    let tap = textureLoad(taa_previous,clamp(q,vec2<i32>(0),last),0);
    return select(center,tap.rgb,depth_error(tap.a*tap.a,edge)<0.06);
}

// Interpolate the outer taps perpendicular to the filter axis. Rounding
// to one row or column would cause a jump at every half-pixel crossing.
fn outer_pair(q:vec2<i32>, axis:vec2<i32>, t:f32, last:vec2<i32>, edge:vec4<f32>, center:vec3<f32>) -> vec3<f32> {
    return mix(outer_color(q,last,edge,center),outer_color(q+axis,last,edge,center),t);
}

// Where motion exposes new surfaces, reconstruct the centred sample from
// this frame alone. Leaving the raw jitter here makes moving silhouettes
// crawl, particularly on objects moving independently of the camera.
fn recenter(p:vec2<i32>, last:vec2<i32>, c:vec4<f32>) -> vec4<f32> {
    if frame.temporal_upscale!=0u { return c; }
    let offset = frame.temporal_jitter.xy*vec2<f32>(0.5,-0.5)*frame.output_size.xy;
    let q = clamp(p+vec2<i32>(sign(offset)),vec2<i32>(0),last);
    let f = abs(offset);
    // During disocclusion the four reconstruction taps can straddle
    // unrelated surfaces. Keep subpixel weights only on the same surface,
    // including the depth encoded by independently moving silhouettes.
    let ax = vec2<i32>(q.x,p.y);
    let ay = vec2<i32>(p.x,q.y);
    let other = vec3<f32>(scene_z(ax),scene_z(ay),scene_z(q));
    let z = vec3<f32>(c.a*c.a);
    let dz = abs(other-z)/max(max(z,other),vec3<f32>(1e-8));
    let support = vec3<f32>(1.0) - smoothstep(vec3<f32>(0.012),vec3<f32>(0.06),dz);
    let w = vec3<f32>(f.x*(1.0-f.y),f.y*(1.0-f.x),f.x*f.y)*support;
    let center = (1.0-f.x)*(1.0-f.y);
    let sum = c.rgb*center + textureLoad(taa_scene,ax,0).rgb*w.x
              + textureLoad(taa_scene,ay,0).rgb*w.y + textureLoad(taa_scene,q,0).rgb*w.z;
    return vec4<f32>(sum/(center+w.x+w.y+w.z),c.a);
}

@fragment fn fs_main(@builtin(position) pos:vec4<f32>) -> @location(0) vec4<f32> {
    let p = vec2<i32>(pos.xy);
    let last = vec2<i32>(frame.output_size.xy)-vec2<i32>(1);
    let rgb = textureLoad(taa_scene,p,0).rgb;
    let depth = scene_z(p);
    let current = vec4<f32>(rgb,sqrt(depth));
    if frame.temporal_weight<=0.0 {return current;}

    let uv = pos.xy*frame.output_size.zw;
    let projected = previous_ndc(uv,depth);
    if projected.z<0.0 {return recenter(p,last,current);}
    let edge = silhouette(p,last,uv,depth,projected);
    let ndc = edge.xyz;
    if any(abs(ndc.xy)>vec2<f32>(1.0)) || ndc.z<0.0 || ndc.z>1.0 {return recenter(p,last,current);}
    let prev = (ndc.xy*vec2<f32>(0.5,-0.5)+0.5)*frame.output_size.xy;
    let motion = length(prev-pos.xy);
    let base = vec2<i32>(floor(prev-0.5));
    let f = fract(prev-0.5);
    let silhouette_motion = edge.w>=0.0;
    // Normalized inner Catmull-Rom weights. Both coefficients stay
    // positive so the depth rejection below remains a coverage fraction.
    let spread = f*(1.0-f);
    var phase = f;
    if silhouette_motion {
        phase += spread*(f-0.5)/(1.0+0.5*spread);
    }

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
        let w = select(1.0-phase,phase,offset==vec2<i32>(1));
        let k = w.x*w.y;
        if k<0.00001 {continue;}
        let tap = textureLoad(taa_previous,q,0);
        let z = tap.a*tap.a;
        let error = depth_error(z,edge);
        let agreement = 1.0-smoothstep(0.012,0.06,error);
        accum += tap.rgb*(k*agreement);
        total += k*agreement;
        mismatch += tap.rgb*(k*(1.0-agreement));
        missed += k*(1.0-agreement);
    }
    // At overlapping silhouettes, jitter can sample a third layer that
    // matches neither depth. A tiny accepted tap must not outweigh the
    // previous pixel's coverage. Recover it only on tracked edges at
    // subpixel speeds, still bounded by this frame's colours below.
    if silhouette_motion && missed>0.0 {
        let coverage = 1.0-smoothstep(0.15,0.5,motion);
        accum += mismatch*coverage;
        total += missed*coverage;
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
    // Native raster samples land at different subpixel phases. Reconstruct
    // the stable pixel centre before testing for changes in reflected or
    // emitted light. A separable quadratic uses the same nine taps as the
    // variance bounds. Negative lobes preserve lettering and fine textures.
    // Upscaled input was already centred by the spatial pass.
    let shift_px = frame.temporal_jitter.xy*vec2<f32>(0.5,-0.5)*frame.output_size.xy;
    let j = select(shift_px,vec2<f32>(0.0),frame.temporal_upscale!=0u);
    // Fade to linear weights on moving silhouettes. Negative lobes
    // otherwise turn a single bright sky sample into a flashing rim.
    var radius = j*j;
    if silhouette_motion {
        radius = mix(radius,abs(j),smoothstep(0.02,0.24,motion));
    }
    let wx = vec3<f32>(0.5*(radius.x-j.x),1.0-radius.x,0.5*(radius.x+j.x));
    let wy = vec3<f32>(0.5*(radius.y-j.y),1.0-radius.y,0.5*(radius.y+j.y));
    var aligned = center*(wx.y*wy.y);
    // Bilinear history adds variance f*(1-f) along each axis on every
    // frame of a pan. Estimate the lost detail from this frame's four
    // axial neighbours while gathering the clipping bounds.
    var detail = vec3<f32>(0.0);
    var lo = center;
    var hi = center;
    var sum = center;
    var squares = center*center;
    for (var i=0;i<9;i=i+1) {
        if i==4 {continue;}
        let q = clamp(p+vec2<i32>(i%3-1,i/3-1),vec2<i32>(0),last);
        let c = to_ycocg(textureLoad(taa_scene,q,0).rgb);
        // Keep component accesses static for the SPIR-V reader.
        let x = select(select(wx.x,wx.y,i%3==1),wx.z,i%3==2);
        let y = select(select(wy.x,wy.y,i/3==1),wy.z,i/3==2);
        aligned += c*(x*y);
        if i%2==1 {
            detail += (center-c)*select(spread.y,spread.x,i/3==1);
        }
        lo = min(lo,c);
        hi = max(hi,c);
        sum += c;
        squares += c*c;
    }
    let mean = sum/9.0;
    let sigma = sqrt(max(squares/9.0-mean*mean,vec3<f32>(0.0)));
    let moving = smoothstep(0.25,5.0,motion);
    let width = sigma*mix(1.65,1.1,moving)+0.002;
    var filtered = accum/total;
    if silhouette_motion && total>0.99 && motion>0.025 {
        // Recover contrast along each axis, omitting the four corners
        // of the 4x4 footprint. Clip the result to this frame below.
        let x = vec2<i32>(1,0);
        let y = vec2<i32>(0,1);
        let lx = outer_pair(base-x,y,phase.y,last,edge,filtered);
        let rx = outer_pair(base+2*x,y,phase.y,last,edge,filtered);
        let ly = outer_pair(base-y,x,phase.x,last,edge,filtered);
        let ry = outer_pair(base+2*y,x,phase.x,last,edge,filtered);
        filtered += 0.62*((filtered-mix(lx,rx,f.x))*spread.x+(filtered-mix(ly,ry,f.y))*spread.y);
    }
    let history = to_ycocg(filtered);
    // Correct only native, camera-reprojected surfaces with matching
    // depth. Leave the uncorrected history for lighting-change detection.
    // A full second-order correction is 0.5. Back off at low speed,
    // where projection jitter can exceed the camera displacement.
    var corrected = history;
    if !silhouette_motion && frame.temporal_upscale==0u && projected.w==0.0
        && depth>0.0 && motion>0.025 && total>0.99 && missed<0.01 {
        corrected += detail*mix(0.30,0.45,smoothstep(0.2,0.5,motion));
    }
    let bounded = clamp(corrected,max(lo,mean-width),min(hi,mean+width));
    let stable = clamp(aligned,lo,hi);
    let delta = abs(history-stable);
    let change = max(delta.x,1.5*max(delta.y,delta.z));
    // A moving light, reflection or emissive texture can change without
    // moving the receiver. At a boundary, variance clipping alone permits
    // either colour. Compare neighbourhoods to distinguish a real change
    // from alternating samples of a stable texture edge.
    var rejection = 0.0;
    if motion<0.25 && change>0.10 {
        var continuous = true;
        var prior_mean = history;
        var prior_min = history;
        var prior_max = history;
        var difference = delta;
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
            let previous = to_ycocg(past.rgb);
            prior_mean += previous;
            prior_min = min(prior_min,previous);
            prior_max = max(prior_max,previous);
            difference += abs(previous-to_ycocg(textureLoad(taa_scene,q,0).rgb));
        }
        let shift = prior_mean/9.0-mean;
        // A one-pixel change of coverage along a high-contrast edge
        // can move the mean by a third of the entire range. Preserve
        // history there unless the new colour lies outside the old
        // neighbourhood or the change extends beyond the edge.
        let novel = abs(stable-clamp(stable,prior_min,prior_max));
        let changed = dot(difference,delta)>4.5*dot(delta,delta) ||
                      dot(novel,delta)>0.45*dot(delta,delta);
        if continuous && changed {
            // Compare the neighbourhood's signed change with this pixel's.
            // A jittered edge can cross the detection threshold every other
            // frame. Fade its history instead of flashing a raw raster sample.
            // A large change or a whole patch relighting still resets at once.
            let support = dot(shift,history-stable)/dot(delta,delta);
            if support>0.25 {
                rejection = max(smoothstep(0.10,0.35,change),smoothstep(0.40,0.85,support));
                if rejection>=1.0 {return current;}
            }
        }
    }
    // Reduce reliance on camera motion for animated surfaces, wind and
    // particles whose previous position is not described by scene depth.
    let reactive = smoothstep(0.025,0.18+sigma.x,change);
    let trust = 1.0-reactive*mix(0.035,0.88,moving);
    if trust<0.2 {return recenter(p,last,current);}
    // A stationary shadow receiver sees a small alternating signal from
    // the PCSS sample set. Keep more of its bounded history only at low
    // contrast and reliable depth. Moving objects and lighting changes
    // keep the normal rejection path, including the first history frames.
    let stationary = 1.0-smoothstep(0.025,0.22,motion);
    let stable_depth = smoothstep(0.85,1.0,total);
    let small_delta = 1.0-smoothstep(0.018,0.09,change);
    let low_contrast = 1.0-smoothstep(0.04,0.16,sigma.x);
    let retain = stationary*stable_depth*small_delta*low_contrast*smoothstep(0.8,0.88,frame.temporal_weight);
    let damping = mix(frame.temporal_weight,max(frame.temporal_weight,0.953),retain);
    var weight = damping*trust*min(1.0,2.0*total);
    if silhouette_motion {
        // A stationary silhouette has only raster jitter. Keep its settled
        // coverage longer, then favour fresh samples as motion increases.
        let settled = smoothstep(0.80,0.89,frame.temporal_weight)*stable_depth;
        let limit = mix(0.96,0.72,smoothstep(0.0,0.46,motion));
        weight = mix(weight,limit,settled);
    }
    if frame.temporal_upscale!=0u {
        // An output pixel near a source texel centre has a reliable new
        // observation. At a corner, favor the reprojected estimate.
        let offset = fract(reconstruction_uv(uv)*frame.viewport.xy)-0.5;
        let confidence = 2.5*exp2(-8.0*dot(offset,offset));
        let temporal = frame.temporal_weight;
        let blend = temporal/(temporal+confidence*(1.0-temporal));
        weight = blend*trust*min(1.0,2.0*total);
    }
    let result = from_ycocg(mix(stable,bounded,weight*(1.0-rejection)));
    return vec4<f32>(clamp(result,vec3<f32>(0.0),vec3<f32>(1.0)),current.a);
}
