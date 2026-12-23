#include "photometry.wgsl"
#include "local_shadow_face.wgsl"
#include "daylight.wgsl"
#include "cloud_shadow.wgsl"

// Reuse the same reverse-Z sun cascades as the geometry. A single
// comparison per sample is sufficient for the integrated shadow.
fn fog_visibility(p: vec3<f32>, view_z: f32) -> f32 {
    var layer = 0u;
    loop {
        if (layer >= frame.counts.y) { return 1.0; }
        if (view_z <= frame.cascade_splits[layer]) { break; }
        layer = layer + 1u;
    }
    let clip = frame.cascades[layer] * vec4<f32>(p, 1.0);
    let uv = vec2<f32>(0.5 + 0.5 * clip.x, 0.5 - 0.5 * clip.y);
    if (any(uv < vec2<f32>(0.0)) || any(uv > vec2<f32>(1.0)) || clip.z < 0.0 || clip.z > 1.0) {
        return 1.0;
    }
    return textureSampleCompareLevel(fog_shadows, fog_compare, uv, i32(layer), clip.z + frame.shadow.y);
}

#include "clouds.wgsl"

// Mean density along a ray for a constant layer below the base and an
// exponential profile above it. Split rays crossing the base analytically.
fn fog_mean_density(y0: f32, y1: f32) -> f32 {
    let low = min(y0,y1);
    let high = max(y0,y1);
    if (high <= 0.0) { return 1.0; }
    let above = high-max(0.0,low);
    if (above < 0.001) { return exp(-max(0.0,0.5*(low+high))); }
    let integral = exp(-max(0.0,low))*(1.0-exp(-above));
    return (max(0.0,-low)+integral)/(high-low);
}

// Integrate the height-dependent medium in front of clouds and distant air.
// Alpha is the fraction of scene radiance transmitted to the viewer.
fn fog_jitter(uv: vec2<f32>) -> f32 {
    let px=floor(uv*frame.viewport.xy);
    return fract(52.982*fract(dot(px,vec2<f32>(0.06711,0.00584))));
}

// The volume has a separate bounded list so beam cost stays independent
// of the number of surface lights. The lamp's fourth color is scattering.
fn fog_local_visibility(i:u32,p:vec3<f32>,delta:vec3<f32>)->f32 {
    let ids=frame.fog_slots;
    let base=select(select(ids.x,ids.y,i==1u),select(ids.z,ids.w,i==3u),i>=2u);
    if base==0u { return 1.0; }
    let lamp=frame.fog_lamps[i];
    let slot=base-1u+local_shadow_face(-delta,lamp.direction_type,lamp.cone.x);
    let clip=frame.slots[slot]*vec4<f32>(p,1.0);
    if clip.w<=0.0 {return 1.0;}
    let q=clip.xyz/clip.w;
    let uv=q.xy*vec2<f32>(0.5,-0.5)+0.5;
    if any(abs(q.xy)>vec2<f32>(1.0)) || q.z<=0.0 || q.z>=1.0 {return 1.0;}
    return textureSampleCompareLevel(fog_shadows,fog_compare,uv,i32(frame.counts.w+slot),q.z+frame.shadow.w);
}

fn local_fog(p:vec3<f32>,eye_ray:vec3<f32>,g:f32)->vec3<f32>{
    var sum=vec3<f32>(0.0);
    for(var i=0u;i<frame.fog_lamp_count;i++){
        let light=frame.fog_lamps[i];
        let delta=light.position_range.xyz-p;
        let d2=max(0.01,dot(delta,delta));
        let f=d2/(light.position_range.w*light.position_range.w);
        if f>=1.0 {continue;}
        let dir=delta*inverseSqrt(d2);
        var window=1.0-f*f;
        if light.direction_type.w>0.5 {
            window*=clamp((dot(-dir,light.direction_type.xyz)-light.cone.x)*light.cone.y,0.0,1.0);
        }
        let phase=(1.0-g*g)/pow(max(0.01,1.0+g*g-2.0*g*dot(eye_ray,dir)),1.5);
        sum+=fog_local_visibility(i,p,delta)*light.color_shadow.rgb*(light.color_shadow.w*window*window*phase*beam_attenuation(light,dir)/max(0.04,d2));
    }
    return sum;
}

fn atmosphere(uv: vec2<f32>, depth: f32,jitter:f32) -> vec4<f32> {
    let clear_air = vec4<f32>(0.0, 0.0, 0.0, 1.0);
    if (frame.air_color.w <= 0.0 && frame.cloud_layer.z <= 0.0 && frame.daylight.x <= 0.0) { return clear_air; }

    let ndc = vec4<f32>(uv.x * 2.0 - 1.0, 1.0 - uv.y * 2.0, max(1e-7, depth), 1.0);
    let v = frame.inv_proj * ndc;
    let ray = normalize(v.xyz);
    // Rotate the ray into world space without subtracting large camera positions.
    let dir = (vec4<f32>(ray, 0.0) * frame.view).xyz;
    let scene = length(v.xyz) / max(abs(v.w), 1e-8);
    let mu = clamp(dot(dir, -frame.sun_dir.xyz), -1.0, 1.0);
    var far_air = cloud_bank(dir,scene,jitter);
    // A depth of zero is sky, which already supplies the horizon radiance.
    if (frame.daylight.x > 0.0 && depth > 0.0 && scene > frame.daylight.y) {
        let span = scene-frame.daylight.y;
        var opacity = 1.0-exp(-span*frame.daylight.x);
        var air = daylight_horizon(max(0.0,mu));
        let extent = frame.daylight.z-frame.daylight.y;
        if (extent > 0.0) {
            let t = span/extent;
            opacity = max(opacity,smoothstep(0.70,1.0,t));
            air *= mix(vec3<f32>(0.27,0.37,0.42),vec3<f32>(1.0),smoothstep(0.23,1.0,t));
        }
        far_air = vec4<f32>(far_air.rgb+far_air.w*opacity*air,far_air.w*(1.0-opacity));
    }
    var start = frame.fog_layer.z;
    var end = min(frame.fog_layer.w, scene);
    if (end <= start || frame.air_color.w <= 0.0) { return far_air; }
    let g = frame.fog_light.y;
    let phase = (1.0 - g*g) / pow(max(0.01, 1.0 + g*g - 2.0*g*mu), 1.5);
    let sunlight = frame.sun_color.rgb * (frame.fog_light.x * phase);
    let noisy = frame.fog_light.z > 0.0 && frame.fog_noise.w > 0.0;
    let shafts = frame.sun_shafts.w > 0.0;
    let shadowed = frame.sun_dir.w > 0.5 && (frame.fog_light.x > 0.0 || shafts);
    let bounce = frame.sun_color.rgb * frame.fog_bounce.rgb * max(0.0,-frame.sun_dir.y);
    let bounced = any(bounce > vec3<f32>(0.0));
    let height = frame.camera_pos.y-frame.fog_layer.x;
    let falloff = frame.fog_layer.y;
    if (!noisy && !shadowed && !bounced && frame.fog_lamp_count==0u) {
        let mean = fog_mean_density((height+dir.y*start)*falloff,(height+dir.y*end)*falloff);
        let t = exp(-frame.air_color.w*mean*(end-start));
        // Keep analytic extinction and approximate the broad shadow at
        // the segment centre, independent of the step budget.
        var direct = sunlight;
        if (frame.fog_light.x > 0.0 && frame.cloud_steps.w > 0.0) {
            direct *= cloud_visibility(frame.camera_pos.xyz + dir*(0.5*(start+end)));
        }
        return vec4<f32>((1.0-t)*(frame.air_color.rgb+direct)+t*far_air.rgb,t*far_air.w);
    }
    // Limit the march to the visible part of the height layer. Even
    // at peak noise density the omitted optical depth is below 1/65536.
    let slope = dir.y*falloff;
    let h0 = height*falloff;
    let top = log(65536.0*max(1.0,2.0*frame.air_color.w*(end-start)));
    let first_h = h0+slope*start;
    let last_h = h0+slope*end;
    if (min(first_h,last_h) >= top) { return far_air; }
    if (first_h > top) { start = (top-h0)/slope; }
    if (last_h > top) { end = (top-h0)/slope; }
    if (end <= start) { return far_air; }

    // Near surfaces truncate most of the volume. Keep at least four
    // samples for sun shafts, without exceeding the requested budget.
    let cells = (end-start)*max(frame.fog_noise.w,abs(dir.y)*falloff);
    let budget = frame.fog_light.w;
    let steps = i32(min(budget,max(4.0,ceil(max(4.0*cells,budget*sqrt((end-start)/(frame.fog_layer.w-frame.fog_layer.z)))))));
    // Forward scattering is strongest looking into the light. Limit
    // the peak independently of the base medium's phase function.
    let beam = frame.sun_color.rgb*frame.sun_shafts.rgb*(0.13+0.87*pow(max(mu,0.0),8.0));
    let range = frame.sun_shafts.w;
    let sun_height = -frame.sun_dir.y;
    let sun_path = min(0.5*range,1.0/max(0.0001,falloff*max(0.0,sun_height)));
    let inv_steps = 1.0/f32(steps);
    // Cloud shadows change much more slowly than branch shadows. Space
    // their samples by travel across the projected cloud field. Cap the
    // count so even the longest jittered shaft step crosses at most one
    // interval. Keep geometry shadow tests at every integration point.
    let cloudy = frame.cloud_steps.w > 0.0 && sun_height > 0.0 && (frame.fog_light.x > 0.0 || shafts);
    var cloud_stride = 0.0;
    var cloud_edge = start;
    var cloud_near = 1.0;
    var cloud_far = 1.0;
    if (cloudy) {
        let projected = dir.xz+dir.y*frame.sun_dir.xz/max(0.04,sun_height);
        var rate = length(projected)*frame.cloud_flow.z;
        if (frame.camera_pos.y+max(start*dir.y,end*dir.y) > frame.cloud_layer.x) {
            rate = max(rate,abs(dir.y)/frame.cloud_layer.y);
        }
        let intervals = max(1.0,min(f32(steps)/3.0,4.0*rate*(end-start)));
        cloud_stride = (end-start)/intervals;
        cloud_far = cloud_visibility(frame.camera_pos.xyz+dir*start);
    }
    // Integrate exponential extinction across each step. Reuse the
    // previous edge so this still costs one height exponential per step.
    let noise_rate = length(dir*vec3<f32>(1.0,2.7,1.0))*frame.fog_noise.w;
    var previous = start;
    var prev_h = h0+slope*start;
    var prev_rho = exp(-max(0.0,prev_h));
    var trans = 1.0;
    var scatter = vec3<f32>(0.0);
    for (var i = 0; i < steps; i = i + 1) {
        // Concentrate samples in the near cascades where branches
        // cast narrow shadows. Integrate the actual segment lengths.
        let u = f32(i+1)*inv_steps;
        let edge = start+(end-start)*select(u,u*(0.36+0.64*u),shafts);
        let stride = edge-previous;
        let d = previous+stride*(0.36+0.28*jitter);
        previous = edge;
        let p = frame.camera_pos.xyz + dir*d;
        let h1 = h0+slope*edge;
        let rho = exp(-max(0.0,h1));
        let dh = h1-prev_h;
        var mean = 0.5*(prev_rho+rho);
        if (abs(dh)>0.002) {
            // Unit density below the base, exponential above it. The
            // endpoint average avoids cancellation for grazing rays.
            mean = (prev_rho-rho + (min(h1,0.0)-min(prev_h,0.0)))/dh;
        }
        prev_h = h1;
        prev_rho = rho;
        var density = frame.air_color.w*mean;
        if (noisy) {
            // Fade unresolved noise to its mean instead of drawing bands
            // when consecutive samples are more than a cell apart.
            let variation = frame.fog_light.z*(1.0-smoothstep(0.45,1.25,noise_rate*stride));
            if (variation>0.0) {
                let q = (p + frame.fog_noise.xyz) * frame.fog_noise.w;
                let local = fog_noise3(q * vec3<f32>(1.0, 2.7, 1.0));
                density *= mix(1.0, 2.0*smoothstep(0.15, 0.85, local), variation);
            }
        }
        var visibility = 1.0;
        if (shadowed) {
            visibility = fog_visibility(p, -ray.z*d);
        }
        if (cloudy) {
            if (d > cloud_edge) {
                cloud_near = cloud_far;
                cloud_stride = min(cloud_stride,end-cloud_edge);
                cloud_edge += cloud_stride;
                cloud_far = cloud_visibility(frame.camera_pos.xyz+dir*cloud_edge);
            }
            visibility *= mix(cloud_far,cloud_near,clamp((cloud_edge-d)/cloud_stride,0.0,1.0));
        }
        var source = frame.air_color.rgb + visibility * sunlight;
        if frame.fog_lamp_count>0u {source+=local_fog(p,dir,g);}
        let view_depth = -ray.z*d;
        if (shafts && visibility > 0.0 && view_depth < range) {
            // Integrate extinction on the path from the scattering point
            // toward the sun through the smooth height profile.
            let h = (p.y-frame.fog_layer.x)*falloff;
            let optical = frame.air_color.w*sun_path*fog_mean_density(h,h+sun_height*sun_path*falloff);
            let fade = 1.0-smoothstep(0.63*range,range,view_depth);
            source += beam*(visibility*fade*exp(-optical));
        }
        if (bounced) {
            source += bounce*mean*mean;
        }
        let through = exp(-density * stride);
        scatter += trans*(1.0-through)*source;
        trans = trans * through;
        if (trans < 0.001) { break; }
    }
    return vec4<f32>(scatter+trans*far_air.rgb, trans*far_air.w);
}
