// Tone mapping (god3.tonemap): bloom mixed in, exposure, then the ACES filmic curve
// (Narkowicz's fit), from the linear HDR target to the output. Feature
// key: SRGB_OUT encodes sRGB in the shader, for outputs that are not an
// sRGB format; LENS applies the view's auto exposure, vignette and grain.
#include "frame.wgsl"
#include "post_pass.wgsl"
#include "fullscreen.wgsl"
#include "weather_fog.wgsl"
#include "volume_resolve.wgsl"
#include "weather_lens.wgsl"
#include "puddles.wgsl"

@vertex
fn vs_main(@builtin(vertex_index) i: u32) -> @builtin(position) vec4<f32> {
    return fullscreen(i, 0.0);
}

fn aces(radiance: vec3<f32>) -> vec3<f32> {
    // Lens filtering and FXAA can dim a mixed pixel below its unfiltered
    // fog correction. Keep negative channels out of the filmic curve.
    let x = max(radiance, vec3<f32>(0.0));
    return clamp((x * (2.51 * x + 0.03)) / (x * (2.43 * x + 0.59) + 0.14), vec3<f32>(0.0), vec3<f32>(1.0));
}

#include "present.wgsl"

// gain is the exposure at p, in output UV.
fn gain(p: vec2<f32>) -> f32 {
    // 1 at the corners.
    let corner = frame.output_size.xy;
    let d = (p * 2.0 - 1.0) * corner;
    let r2 = dot(d, d) / dot(corner, corner);
    var g = frame.env.y * (1.0 - frame.lens.x * r2 * r2);
#ifdef LENS
    if (frame.lens.w > 0.5) {
        g = g * exp2(textureLoad(auto_exposure, vec2<i32>(0), 0).r);
    }
#endif
    return g;
}

#ifdef LENS
#include "grade.wgsl"

// grain returns c with noise added where the eye sees it evenly: on the
// square root of the light.
fn grain(c: vec3<f32>, pos: vec2<f32>) -> vec3<f32> {
    var q = fract(vec3<f32>(pos.x, pos.y, frame.lens.z) * vec3<f32>(0.1031, 0.1030, 0.0973));
    q = q + vec3<f32>(dot(q, q.yzx + vec3<f32>(33.33)));
    let noise = fract((q.x + q.y) * q.z) - 0.5;
    let s = clamp(sqrt(c) + noise * frame.lens.y * 0.25, vec3<f32>(0.0), vec3<f32>(1.0));
    return s * s;
}
#endif

#ifdef FXAA
#include "fxaa.wgsl"
#endif

fn optical_uv(uv:vec2<f32>)->vec2<f32>{
    if(frame.optics.x==0.0){return uv;}
    let p=uv-0.5;
    return clamp(uv+p*dot(p,p)*frame.optics.x,vec2<f32>(0.0),vec2<f32>(1.0)-frame.viewport.zw*0.5);
}
fn curve_lookup(channel:u32,value:f32)->f32{
    let at=clamp(value,0.0,1.0)*16.0;
    let j=min(u32(at),15u);
    return mix(frame.tone_curve[j][channel],frame.tone_curve[j+1u][channel],at-f32(j));
}
fn skin_diffuse(uv:vec2<f32>,center:vec3<f32>)->vec3<f32>{
    if frame.grade.w<0.5 {return center;}
    let p=uv*frame.viewport.xy;
    let radius=-textureLoad(hdr,vec2<i32>(p),0).a;
    if radius<0.45 {return center;}
    let z=lens_distance(lens_clip(uv,lens_depth(uv)));
    var sum=center;
    var total=vec3<f32>(1.0);
    for(var i=0;i<12;i++){
        let a=f32(i)*2.399963;
        let r=(f32(i)+0.5)/12.0;
        let q=clamp(p+radius*r*vec2<f32>(cos(a),sin(a)),vec2<f32>(0.5),frame.viewport.xy-0.5);
        let tap=textureLoad(hdr,vec2<i32>(q),0);
        if tap.a>=0.0{continue;}
        let other=q*frame.viewport.zw;
        let d=lens_distance(lens_clip(other,lens_depth(other)));
        let w=exp(-vec3<f32>(2.1,5.6,11.0)*r*r)*(1.0-smoothstep(0.004,0.023,abs(z-d)));
        sum+=tap.rgb*w;
        total+=w;
    }
    return sum/total;
}

fn shade_scene(screen_uv: vec2<f32>, radiance: vec3<f32>) -> vec3<f32> {
    let filtered = lens_filter(screen_uv,skin_diffuse(screen_uv,radiance));
    var hdr_c = filtered.rgb;
    if frame.water_light.z>0.0 && filtered.w>0.0 {
        hdr_c = puddle_reflection(screen_uv,hdr_c,filtered.w);
    }
    // The neighbouring HDR texels predate the reflection. Carry the
    // centre's contribution into local filters too, otherwise FXAA
    // mistakes the reflected object for a single bright pixel.
    let reflection_delta = hdr_c - filtered.rgb;
    var glow = vec3<f32>(0.0);
    if (frame.post.x > 0.0) {
        // The first bloom level, drawn in the top-left frame.post.zw texels
        // of its texture: sampled inside that part (clamp-to-edge there).
        let b = clamp(screen_uv * frame.post.zw, vec2<f32>(0.5), frame.post.zw - vec2<f32>(0.5));
        glow = textureSampleLevel(bloom, post_sampler, b / vec2<f32>(textureDimensions(bloom)), 0.0).rgb * frame.post.y;
        hdr_c = mix(hdr_c, glow, frame.post.x);
    }
    if (frame.optics.y>0.0){
        var streak=vec3<f32>(0.0);
        for(var i=1;i<=8;i++){
            let offset=vec2<f32>(f32(i*i)*0.6,0.0);
            let p=screen_uv*frame.viewport.xy;
            let a=textureSampleLevel(hdr,post_sampler,target_uv(p+offset),0.0).rgb;
            let b=textureSampleLevel(hdr,post_sampler,target_uv(p-offset),0.0).rgb;
            streak+=(max(a-1.0,vec3<f32>(0.0))+max(b-1.0,vec3<f32>(0.0)))/f32(i);
        }
        hdr_c+=frame.optics.y*streak*0.18;
    }
    let fog = resolve_air(screen_uv,radiance);
    let tap_air = vec4<f32>(fog.rgb + reflection_delta*((1.0-frame.post.x)*fog.w),fog.w);
    var linear_scene=hdr_c*fog.w+fog.rgb;
    if (frame.immersion.w>0.0) {
        let clip=lens_clip(screen_uv,lens_depth(screen_uv));
        let homogeneous=frame.inv_view_proj*clip;
        let point=homogeneous.xyz/max(0.00001,homogeneous.w);
        let ray=point-frame.camera_pos.xyz;
        let dist=length(ray);
        var path=dist;
        if (ray.y>0.0001) {
            path*=clamp((frame.water_tint.w-frame.camera_pos.y+0.10)/ray.y,0.0,1.0);
        }
        let extinction=exp(-frame.immersion.rgb*path);
        let t=frame.climate.w;
        let uv=point.xz*4.3;
        let band=sin(uv.x+sin(uv.y+t)+t)+cos(uv.y*1.4+sin(uv.x-t));
        let caustic=frame.water_light.x*exp(-abs(band)*7.0)*exp(-0.23*max(0.0,frame.water_tint.w-point.y));
        let water=linear_scene*(1.0+caustic*frame.sun_color.rgb)*extinction+frame.water_tint.rgb*(1.0-extinction);
        linear_scene=mix(linear_scene,water,frame.immersion.w);
    }
    let c = linear_scene * gain(screen_uv);
    var m = aces(c);
#ifdef FXAA
    if (filtered.w > 0.0 && frame.immersion.w==0.0) {
        let aa = fxaa(screen_uv * frame.viewport.xy, m, glow, tap_air);
        m = mix(m,aa,filtered.w);
    }
#endif
#ifdef LENS
    if (frame.balance.x > 0.0) {
        m = grade_scene(m, screen_uv, glow, tap_air, filtered.w*(1.0-frame.immersion.w));
    }
    if (frame.lens.y > 0.0) {
        m = grain(m, screen_uv * frame.output_size.xy);
    }
#endif
    var graded=lens_grade(m);
    if (frame.optics.w>0.0) {
        graded=vec3<f32>(curve_lookup(0u,graded.r),curve_lookup(1u,graded.g),curve_lookup(2u,graded.b));
    }
    if (frame.display.y>0.0) {
        // Encode a unit-range signal through spatial and temporal passes.
        // Diffuse white at unit radiance, exponential shoulder up to peak.
        let white=frame.display.x;
        let shoulder=1.0-exp(-max(c-1.0,vec3<f32>(0.0))*white/max(1.0-white,0.0001));
        graded=white*min(graded/0.8037974,vec3<f32>(1.0))+(1.0-white)*shoulder;
    }
    return graded;
}

@fragment
fn fs_main(@builtin(position) pos: vec4<f32>) -> @location(0) vec4<f32> {
#ifdef SUPERSAMPLE
    // Each sample has its own depth. Resolve after atmosphere and tone
    // mapping so sky radiance cannot bleed through foreground silhouettes.
    var sum = vec3<f32>(0.0);
    for (var i=0; i<4; i=i+1) {
        let p = vec2<i32>(pos.xy)*2 + vec2<i32>(i & 1, i >> 1);
        let uv = optical_uv((vec2<f32>(p)+0.5)*frame.viewport.zw);
        sum += shade_scene(uv,textureLoad(hdr,vec2<i32>(uv*frame.viewport.xy),0).rgb);
    }
    let m = sum*0.25;
#else
#ifdef FSR_INPUT
    let uv = optical_uv(pos.xy*frame.viewport.zw);
    let linear = shade_scene(uv,textureLoad(hdr,vec2<i32>(uv*frame.viewport.xy),0).rgb);
    // EASU expects perceptual colour. Store gamma 2 and undo after filtering.
    var m = sqrt(max(linear,vec3<f32>(0.0)));
    if frame.temporal_upscale==2u {m=srgb(clamp(linear,vec3<f32>(0.0),vec3<f32>(1.0)));}
#else
    let screen_uv = optical_uv(reconstruction_uv(pos.xy * frame.output_size.zw));
    var hdr_c: vec3<f32>;
    if (frame.optics.x==0.0 && all(frame.output_size.xy == frame.viewport.xy)) {
        hdr_c = textureLoad(hdr, vec2<i32>(pos.xy), 0).rgb;
    } else if (frame.temporal_upscale!=0u && frame.temporal_weight>0.0) {
        // A compact separable cubic kernel keeps close samples sharp
        // without negative weights at high-contrast silhouette edges.
        let q = screen_uv*frame.viewport.xy-0.5;
        let f = fract(q);
        let tap = floor(q)+0.5+f*f*(3.0-2.0*f);
        hdr_c = textureSampleLevel(hdr,post_sampler,target_uv(tap),0.0).rgb;
    } else {
        hdr_c = textureSampleLevel(hdr, post_sampler, target_uv(screen_uv * frame.viewport.xy), 0.0).rgb;
    }
    let m = shade_scene(screen_uv,hdr_c);
#endif
#endif
#ifdef EDGE_INPUT
    return vec4<f32>(m,sqrt(dot(m,vec3<f32>(0.2126,0.7152,0.0722))));
#else
    return present_scene(pos.xy,m);
#endif
}
