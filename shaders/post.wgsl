// Tone mapping (god3.tonemap): bloom mixed in, exposure, then the ACES filmic curve
// (Narkowicz's fit), from the linear HDR target to the output. Feature
// key: SRGB_OUT encodes sRGB in the shader, for outputs that are not an
// sRGB format.
#include "frame.wgsl"
#include "post_pass.wgsl"
#include "fullscreen.wgsl"
#include "fog.wgsl"
#include "volume_resolve.wgsl"
#include "lens.wgsl"

@vertex
fn vs_main(@builtin(vertex_index) i: u32) -> @builtin(position) vec4<f32> {
    return fullscreen(i, 0.0);
}

fn aces(x: vec3<f32>) -> vec3<f32> {
    return clamp((x * (2.51 * x + 0.03)) / (x * (2.43 * x + 0.59) + 0.14), vec3<f32>(0.0), vec3<f32>(1.0));
}

#include "present.wgsl"

#ifdef FXAA
#include "fxaa.wgsl"
#endif

fn shade_scene(screen_uv: vec2<f32>, radiance: vec3<f32>) -> vec3<f32> {
    let filtered = lens_filter(screen_uv,radiance);
    var hdr_c = filtered.rgb;
    var glow = vec3<f32>(0.0);
    if (frame.post.x > 0.0) {
        // The first bloom level, drawn in the top-left frame.post.zw texels
        // of its texture: sampled inside that part (clamp-to-edge there).
        let b = clamp(screen_uv * frame.post.zw, vec2<f32>(0.5), frame.post.zw - vec2<f32>(0.5));
        glow = textureSampleLevel(bloom, post_sampler, b / vec2<f32>(textureDimensions(bloom)), 0.0).rgb * frame.post.y;
        hdr_c = mix(hdr_c, glow, frame.post.x);
    }
    let fog = resolve_air(screen_uv,radiance);
    // Lens filtering can dim a mixed pixel below its unfiltered edge
    // correction. Keep negative channels out of the filmic curve.
    let c = max(hdr_c * fog.w + fog.rgb, vec3<f32>(0.0)) * frame.env.y;
    var m = aces(c);
#ifdef FXAA
    if (filtered.w > 0.0) {
        let aa = fxaa(screen_uv * frame.viewport.xy, m, glow, fog);
        m = mix(m,aa,filtered.w);
    }
#endif
    return lens_grade(screen_uv,m);
}

@fragment
fn fs_main(@builtin(position) pos: vec4<f32>) -> @location(0) vec4<f32> {
#ifdef SUPERSAMPLE
    // Each sample has its own depth. Resolve after atmosphere and tone
    // mapping so sky radiance cannot bleed through foreground silhouettes.
    var sum = vec3<f32>(0.0);
    for (var i=0; i<4; i=i+1) {
        let p = vec2<i32>(pos.xy)*2 + vec2<i32>(i & 1, i >> 1);
        let uv = (vec2<f32>(p)+0.5)*frame.viewport.zw;
        sum += shade_scene(uv,textureLoad(hdr,p,0).rgb);
    }
    let m = sum*0.25;
#else
#ifdef FSR_INPUT
    let uv = pos.xy*frame.viewport.zw;
    let linear = shade_scene(uv,textureLoad(hdr,vec2<i32>(pos.xy),0).rgb);
    // EASU expects perceptual colour. Store gamma 2 and undo after filtering.
    let m = sqrt(max(linear,vec3<f32>(0.0)));
#else
    let screen_uv = pos.xy * frame.output_size.zw;
    var hdr_c: vec3<f32>;
    if (all(frame.output_size.xy == frame.viewport.xy)) {
        hdr_c = textureLoad(hdr, vec2<i32>(pos.xy), 0).rgb;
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
