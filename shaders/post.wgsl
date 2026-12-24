// Tone mapping (god3.tonemap): bloom mixed in, exposure, then the ACES filmic curve
// (Narkowicz's fit) or AgX, from the linear HDR target to the output. Feature
// key: SRGB_OUT encodes sRGB in the shader, for outputs that are not an
// sRGB format; LENS applies the view's auto exposure, vignette and grain.
#include "frame.wgsl"
#include "post_pass.wgsl"
#include "fullscreen.wgsl"
#include "weather_fog.wgsl"
#include "volume_resolve.wgsl"
#include "weather_lens.wgsl"
#include "puddles.wgsl"
#include "smoke.wgsl"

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

// AgX by Troy Sobotka, with Benjamin Wrensch's polynomial for its sigmoid.
// Mixing the channels before the curve and undoing it afterwards lets a
// bright saturated colour fade to white instead of shifting hue.
fn agx(radiance: vec3<f32>) -> vec3<f32> {
    let inset = mat3x3<f32>(
        vec3<f32>(0.842479062, 0.042328242, 0.042375655),
        vec3<f32>(0.078433600, 0.878468636, 0.078433600),
        vec3<f32>(0.079223745, 0.079166127, 0.879142974));
    let outset = mat3x3<f32>(
        vec3<f32>(1.196879006, -0.052896852, -0.052971636),
        vec3<f32>(-0.098020881, 1.151903130, -0.098043450),
        vec3<f32>(-0.099029744, -0.098961177, 1.151073673));
    let ev = log2(max(inset * max(radiance, vec3<f32>(0.0)), vec3<f32>(1e-10)));
    let x = clamp((ev + 12.47393) / 16.5, vec3<f32>(0.0), vec3<f32>(1.0));
    let x2 = x * x;
    let x4 = x2 * x2;
    let c = 15.5*x4*x2 - 40.14*x4*x + 31.96*x4 - 6.868*x2*x + 0.4298*x2 + 0.1191*x - 0.00232;
    return pow(clamp(outset * c, vec3<f32>(0.0), vec3<f32>(1.0)), vec3<f32>(2.2));
}

fn tone_map(radiance: vec3<f32>) -> vec3<f32> {
    if (frame.grade.x > 0.5) { return agx(radiance); }
    return aces(radiance);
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

#ifdef EFFECTS
// The lens flare and halation at the pixel, which its filters' taps share.
var<private> glow_here: vec3<f32>;
#endif

#ifdef EFFECTS
fn locally(light: vec3<f32>, p: vec2<f32>) -> vec3<f32> {
    if (look.info.w == 0u) { return light; }
    return light * local_gain(light, p);
}
#endif

// developed is what light becomes on the display at p, in output UV.
fn developed(light: vec3<f32>, p: vec2<f32>) -> vec3<f32> {
#ifdef EFFECTS
    return tone_map(locally(light * gain(p), p) + glow_here);
#else
    return tone_map(light * gain(p));
#endif
}

#ifdef EFFECTS
#include "look_pass.wgsl"
#include "color_table.wgsl"
#include "local_gain.wgsl"
#include "hot_uv.wgsl"
#endif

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
#include "skin_diffusion.wgsl"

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
    var fog = resolve_air(screen_uv,radiance);
    if frame.smoke_box.w>0.0 {
        let plume=smoke_ray(screen_uv);
        fog=vec4<f32>(plume.rgb+plume.w*fog.rgb,plume.w*fog.w);
    }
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
        let cell=(point.xz-frame.ground_patch.xy)*frame.ground_patch.z;
        let simulated=frame.ground_patch.w>0.0 && all(cell>=vec2<f32>(0.0)) && all(cell<=vec2<f32>(frame.ground_patch.w-1.0));
        let caustic=select(frame.water_light.x,0.0,simulated)*exp(-abs(band)*7.0)*exp(-0.23*max(0.0,frame.water_tint.w-point.y));
        let water=linear_scene*(1.0+caustic*frame.sun_color.rgb)*extinction+frame.water_tint.rgb*(1.0-extinction);
        linear_scene=mix(linear_scene,water,frame.immersion.w);
    }
#ifdef EFFECTS
    glow_here = vec3<f32>(0.0);
    if (look.info.z > 0u) {
        let size = 1.0 / look.glow_size.xy;
        glow_here = textureSampleLevel(look_glow, post_sampler, clamp(screen_uv * size, vec2<f32>(0.5), size - 0.5) * look.glow_size.zw, 0.0).rgb;
    }
    let c = locally(linear_scene * gain(screen_uv), screen_uv) + glow_here;
#else
    let c = linear_scene * gain(screen_uv);
#endif
    var m = tone_map(c);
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
#ifdef EFFECTS
    if (look.info.x > 0u) { graded = table_look(graded); }
#endif
    if (frame.display.y>0.0) {
        // Encode a unit-range signal through spatial and temporal passes.
        // Diffuse white at unit radiance, exponential shoulder up to peak.
        let white=frame.display.x;
        var shoulder=1.0-exp(-max(c-1.0,vec3<f32>(0.0))*white/max(1.0-white,0.0001));
#ifdef EFFECTS
        if (look.info.x > 0u) { shoulder = table_highlight(shoulder); }
#endif
        graded=white*min(graded/tone_map(vec3<f32>(1.0)),vec3<f32>(1.0))+(1.0-white)*shoulder;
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
#ifdef EFFECTS
        let uv = hot_uv(optical_uv((vec2<f32>(p)+0.5)*frame.viewport.zw));
        sum += shade_scene(uv,hot_scene(uv));
#else
        let uv = optical_uv((vec2<f32>(p)+0.5)*frame.viewport.zw);
        sum += shade_scene(uv,textureLoad(hdr,vec2<i32>(uv*frame.viewport.xy),0).rgb);
#endif
    }
    let m = sum*0.25;
#else
#ifdef FSR_INPUT
#ifdef EFFECTS
    let uv = hot_uv(optical_uv(pos.xy*frame.viewport.zw));
    let linear = shade_scene(uv,hot_scene(uv));
#else
    let uv = optical_uv(pos.xy*frame.viewport.zw);
    let linear = shade_scene(uv,textureLoad(hdr,vec2<i32>(uv*frame.viewport.xy),0).rgb);
#endif
    // EASU expects perceptual colour. Store gamma 2 and undo after filtering.
    var m = sqrt(max(linear,vec3<f32>(0.0)));
    if frame.temporal_upscale==3u {m=linear;}
    if frame.temporal_upscale==2u {m=srgb(clamp(linear,vec3<f32>(0.0),vec3<f32>(1.0)));}
#else
#ifdef EFFECTS
    let screen_uv = hot_uv(optical_uv(reconstruction_uv(pos.xy * frame.output_size.zw)));
    let straight = frame.optics.x==0.0 && look.heat.x==0.0;
#else
    let screen_uv = optical_uv(reconstruction_uv(pos.xy * frame.output_size.zw));
    let straight = frame.optics.x==0.0;
#endif
    var hdr_c: vec3<f32>;
    if (straight && all(frame.output_size.xy == frame.viewport.xy)) {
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
