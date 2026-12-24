#include "photometry.wgsl"
#ifdef TROGON_LIGHT_EXTRAS
#include "light_image.wgsl"
#endif
#include "local_shadow_face.wgsl"
#include "daylight.wgsl"
#include "cloud_shadow.wgsl"
#include "fog_grid.wgsl"

// Integrate the shadow footprint of a shaft segment with a symmetric
// pair of filtered comparisons. Both positions stay inside the segment.
fn fog_cascade(p: vec3<f32>, delta: vec3<f32>, layer: u32, pair: bool) -> f32 {
    let clip = frame.cascades[layer] * vec4<f32>(p, 1.0);
    let uv = vec2<f32>(0.5 + 0.5 * clip.x, 0.5 - 0.5 * clip.y);
    if (any(uv < vec2<f32>(0.0)) || any(uv > vec2<f32>(1.0)) || clip.z < 0.0 || clip.z > 1.0) {
        return 1.0;
    }
    let z = clip.z + frame.shadow.y;
    if (!pair) {
        return textureSampleCompareLevel(fog_shadows, fog_compare, uv, i32(layer), z);
    }
    let offset = frame.cascades[layer] * vec4<f32>(delta, 0.0);
    let duv = vec2<f32>(0.5, -0.5)*offset.xy;
    let a = textureSampleCompareLevel(fog_shadows, fog_compare, uv-duv, i32(layer), z-offset.z);
    let b = textureSampleCompareLevel(fog_shadows, fog_compare, uv+duv, i32(layer), z+offset.z);
    return 0.5*(a+b);
}

fn fog_visibility(p: vec3<f32>, view_z: f32, delta: vec3<f32>, pair: bool) -> f32 {
    var layer = 0u;
    var near = 0.0;
    loop {
        if (layer >= frame.counts.y) { return 1.0; }
        if (view_z <= frame.cascade_splits[layer]) { break; }
        near = frame.cascade_splits[layer];
        layer = layer + 1u;
    }
    let shade = fog_cascade(p,delta,layer,pair);
    // Use the same overlap as surface shadows when crossing a split.
    let far = frame.cascade_splits[layer];
    let blend_start = far - (far-near)*frame.cluster_z.w;
    if (pair && layer+1u < frame.counts.y && view_z > blend_start) {
        let outer = fog_cascade(p,delta,layer+1u,pair);
        return mix(shade,outer,smoothstep(blend_start,far,view_z));
    }
    return shade;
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

fn fog_jitter(uv: vec2<f32>) -> f32 {
    let px=floor(uv*frame.viewport.xy);
    return fract(52.982*fract(dot(px,vec2<f32>(0.06711,0.00584))));
}

// The volume has a separate bounded list so beam cost stays independent
// of the number of surface lights. The lamp's fourth color is scattering.
fn fog_local_visibility(i:u32,p:vec3<f32>,delta:vec3<f32>)->f32 {
    let base=frame.fog_slots[i/4u][i%4u];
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

#ifdef TROGON_LIGHT_EXTRAS
fn fog_moon_cascade(p: vec3<f32>, layer: u32) -> f32 {
    let clip = frame.moon_cascades[layer] * vec4<f32>(p, 1.0);
    let uv = vec2<f32>(0.5 + 0.5 * clip.x, 0.5 - 0.5 * clip.y);
    if (any(uv < vec2<f32>(0.0)) || any(uv > vec2<f32>(1.0)) || clip.z < 0.0 || clip.z > 1.0) { return 1.0; }
    return textureSampleCompareLevel(fog_shadows, fog_compare, uv, i32(frame.light_extra.w + layer), clip.z + frame.shadow.y);
}

// How much of the second directional light reaches a point in the air.
fn fog_moon_visibility(p: vec3<f32>, view_z: f32) -> f32 {
    for (var c = 0u; c < u32(frame.moon_dir.w); c++) {
        if (view_z <= frame.cascade_splits[c]) { return fog_moon_cascade(p, c); }
    }
    return 1.0;
}

// The light of a tube: that of the part of its axis the point sees, from
// where it is nearest. fillFogLamps leaves its intensity in the colour.
fn tube_fog(light: Light, i: u32, p: vec3<f32>, eye_ray: vec3<f32>, g: f32) -> vec3<f32> {
    let to = p - light.position_range.xyz;
    let half_length = max(length(light.cone.xyz), 1e-3);
    let axis = light.cone.xyz / half_length;
    let along = dot(to, axis);
    let near = to - axis * clamp(along, -half_length, half_length);
    let d2 = max(0.01, dot(near, near));
    let f = d2 / (light.position_range.w * light.position_range.w);
    if (f >= 1.0) { return vec3<f32>(0.0); }
    let away = max(length(to - axis * along), max(light.cone.w, 0.05));
    let seen = (atan((half_length - along) / away) + atan((half_length + along) / away)) / (2.0 * half_length * away);
    let phase = (1.0 - g * g) / pow(max(0.01, 1.0 + g * g + 2.0 * g * dot(eye_ray, near) * inverseSqrt(d2)), 1.5);
    return fog_local_visibility(i, p, -to) * light.color_shadow.rgb * (light.color_shadow.w * (1.0 - f * f) * (1.0 - f * f) * phase * seen);
}
#endif

fn local_fog(p:vec3<f32>,eye_ray:vec3<f32>,g:f32)->vec3<f32>{
    var sum=vec3<f32>(0.0);
    for(var i=0u;i<frame.fog_lamp_count;i++){
        let light=frame.fog_lamps[i];
#ifdef TROGON_LIGHT_EXTRAS
        if light.direction_type.w < -0.5 {
            sum+=tube_fog(light,i,p,eye_ray,g);
            continue;
        }
#endif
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
#ifdef TROGON_LIGHT_EXTRAS
        // fillFogLamps adds the picture to the type in 1/256ths. A beam is
        // smooth along the eye ray: a sixty-fourth of it is sharp enough.
        let picture=u32(fract(light.direction_type.w)*256.0+0.5);
        if picture>0u {
            if window<=0.0 {continue;}
            sum+=fog_local_visibility(i,p,delta)*light.color_shadow.rgb*projected_image(light,picture,dir,0.03125)*
                (light.color_shadow.w*window*window*phase*beam_attenuation(light,dir)/max(0.04,d2));
            continue;
        }
#endif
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
#ifdef CLIPPED_VIEW
    // Depth 0 lies past infinity here, except in a corner of the image.
    let scene = length(v.xyz) / max(v.w, 1e-8);
#else
    let scene = length(v.xyz) / max(abs(v.w), 1e-8);
#endif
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
#ifdef TROGON_LIGHT_EXTRAS
    // The moon lights this fog as the sun does, beams included.
    let moon_mu = dot(dir, -frame.moon_dir.xyz);
    let moon_beam = frame.sun_shafts.rgb * (0.13 + 0.87 * pow(max(moon_mu, 0.0), 8.0));
    let moonlight = frame.moon_color.rgb * (frame.fog_light.x * (1.0 - g*g) / pow(max(0.01, 1.0 + g*g - 2.0*g*moon_mu), 1.5));
    let moonlit = any(frame.moon_color.rgb > vec3<f32>(0.0)) && (frame.fog_light.x > 0.0 || frame.sun_shafts.w > 0.0);
    if (frame.fog_grid.z > 0.0) {
        // Volumes in front hide the fog and clouds behind them.
        far_air = vec4<f32>(far_air.rgb * fog_until(fog_atlas, post_sampler, uv, scene).a, far_air.w);
    }
#endif
    let noisy = frame.fog_light.z > 0.0 && frame.fog_noise.w > 0.0;
    let shafts = frame.sun_shafts.w > 0.0;
    let shadowed = frame.sun_dir.w > 0.5 && (frame.fog_light.x > 0.0 || shafts);
    let bounce = frame.sun_color.rgb * frame.fog_bounce.rgb * max(0.0,-frame.sun_dir.y);
    let bounced = any(bounce > vec3<f32>(0.0));
    let height = frame.camera_pos.y-frame.fog_layer.x;
    let falloff = frame.fog_layer.y;
#ifdef TROGON_LIGHT_EXTRAS
    let plain = !moonlit && frame.fog_grid.z <= 0.0;
#else
    let plain = true;
#endif
    if (plain && !noisy && !shadowed && !bounced && frame.fog_lamp_count==0u) {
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

    let budget = frame.fog_light.w;
    var steps = i32(budget);
    // Anchor the shaft intervals to the camera, independent of the
    // terminating surface. A changing depth clips only the last cell.
    // Reserve at least 3/8 of the march for distant fog and clouds.
    let range = frame.sun_shafts.w;
    let split = min(range/max(0.001,-ray.z),mix(start,frame.fog_layer.w,0.625));
    let near_steps = floor(0.625*budget);
    let fixed_grid = shafts && split > start && near_steps >= 1.0;
    var near_stride = 0.0;
    var far_stride = 0.0;
    if (fixed_grid) {
        near_stride = (split-start)/near_steps;
        far_stride = (frame.fog_layer.w-split)/(budget-near_steps);
    } else {
        let cells = (end-start)*max(frame.fog_noise.w,abs(dir.y)*falloff);
        let visible = (end-start)/(frame.fog_layer.w-frame.fog_layer.z);
        steps = i32(min(budget,max(4.0,ceil(max(4.0*cells,budget*sqrt(visible))))));
    }
    // Shape the forward lobe independently of screen coverage. Sun
    // cascades and cloud shadows determine the visible part of it.
    let forward = max(mu,0.0);
    let beam = frame.sun_color.rgb*frame.sun_shafts.rgb*
               (0.13+0.87*pow(forward,8.0)+0.8*pow(forward,30.0));
    let sun_height = -frame.sun_dir.y;
    let sun_path = min(0.5*range,1.0/max(0.0001,falloff*max(0.0,sun_height)));
    let inv_steps = 1.0/f32(steps);
    // Cloud shadows change much more slowly than branch shadows. Space
    // their samples by travel across the projected cloud field. Cap the
    // count so the longest step crosses at most one interval. Keep
    // geometry shadow tests at every integration point.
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
        cloud_stride = max((end-start)/intervals,near_stride);
        if (end > split) { cloud_stride = max(cloud_stride,min(far_stride,end-split)); }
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
        let index = f32(i+1);
        var edge = start+(end-start)*(index*inv_steps);
        if (fixed_grid) {
            edge = start + min(index,near_steps)*near_stride + max(0.0,index-near_steps)*far_stride;
            edge = min(edge,end);
        }
        let stride = edge-previous;
        // A common midpoint keeps the paired taps, light falloff and
        // cloud visibility aligned as the atmosphere history advances.
        let d = previous+stride*select(0.36+0.28*jitter,0.5,shafts);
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
        let view_depth = -ray.z*d;
        let in_beam = shafts && view_depth < range;
        var visibility = 1.0;
        if (shadowed) {
            visibility = fog_visibility(p,view_depth,dir*(0.25*stride),in_beam);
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
        if (in_beam && visibility > 0.0) {
            // Integrate extinction on the path from the scattering point
            // toward the sun through the smooth height profile.
            let h = h0+slope*d;
            let optical = frame.air_color.w*sun_path*fog_mean_density(h,h+sun_height*sun_path*falloff);
            let fade = 1.0-smoothstep(0.63*range,range,view_depth);
            source += beam*(visibility*fade*exp(-optical));
        }
        if (bounced) {
            source += bounce*mean*mean;
        }
        let through = exp(-density * stride);
#ifdef TROGON_LIGHT_EXTRAS
        if (moonlit) {
            let open = fog_moon_visibility(p, view_depth) * moon_cloud_visibility(p);
            var glow = moonlight;
            if (in_beam) { glow += frame.moon_color.rgb * moon_beam * (1.0 - smoothstep(0.63 * range, range, view_depth)); }
            source += open * glow;
        }
        if (frame.fog_grid.z > 0.0) { source *= fog_until(fog_atlas, post_sampler, uv, d).a; }
#endif
        scatter += trans*(1.0-through)*source;
        trans = trans * through;
        if (edge >= end || trans < 0.001) { break; }
    }
    return vec4<f32>(scatter+trans*far_air.rgb, trans*far_air.w);
}
