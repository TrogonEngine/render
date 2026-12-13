// Tone mapping (god3.tonemap): bloom mixed in, exposure, then the ACES filmic curve
// (Narkowicz's fit), from the linear HDR target to the output. Feature
// key: SRGB_OUT encodes sRGB in the shader, for outputs that are not an
// sRGB format.
#include "frame.wgsl"
#include "post_pass.wgsl"
#include "fullscreen.wgsl"

@vertex
fn vs_main(@builtin(vertex_index) i: u32) -> @builtin(position) vec4<f32> {
    return fullscreen(i, 0.0);
}

fn aces(x: vec3<f32>) -> vec3<f32> {
    return clamp((x * (2.51 * x + 0.03)) / (x * (2.43 * x + 0.59) + 0.14), vec3<f32>(0.0), vec3<f32>(1.0));
}

fn srgb(c: vec3<f32>) -> vec3<f32> {
    let lo = c * 12.92;
    let hi = 1.055 * pow(c, vec3<f32>(1.0 / 2.4)) - 0.055;
    return select(hi, lo, c <= vec3<f32>(0.0031308));
}

#ifdef FXAA
#include "fxaa.wgsl"
#endif

@fragment
fn fs_main(@builtin(position) pos: vec4<f32>) -> @location(0) vec4<f32> {
    let screen_uv = pos.xy * frame.output_size.zw;
    var hdr_c: vec3<f32>;
    if (all(frame.output_size.xy == frame.viewport.xy)) {
        hdr_c = textureLoad(hdr, vec2<i32>(pos.xy), 0).rgb;
    } else {
        hdr_c = textureSampleLevel(hdr, post_sampler, target_uv(screen_uv * frame.viewport.xy), 0.0).rgb;
    }
    var glow = vec3<f32>(0.0);
    if (frame.post.x > 0.0) {
        // The first bloom level, drawn in the top-left frame.post.zw texels
        // of its texture: sampled inside that part (clamp-to-edge there).
        let b = clamp(screen_uv * frame.post.zw, vec2<f32>(0.5), frame.post.zw - vec2<f32>(0.5));
        glow = textureSampleLevel(bloom, post_sampler, b / vec2<f32>(textureDimensions(bloom)), 0.0).rgb * frame.post.y;
        hdr_c = mix(hdr_c, glow, frame.post.x);
    }
    let c = hdr_c * frame.env.y;
    var m = aces(c);
#ifdef FXAA
    m = fxaa(screen_uv * frame.viewport.xy, m, glow);
#endif
    // Composite in display-linear space. Filtering opaque pixels next
    // to transparent black gives premultiplied colour at the edges.
    if (frame.hud.z > 0.0 && frame.hud_opacity > 0.0) {
        let uv = (pos.xy - frame.hud.xy) * frame.hud.zw;
        if (uv.x >= 0.0 && uv.y >= 0.0 && uv.x < 1.0 && uv.y < 1.0) {
            let overlay = textureSampleLevel(prompt, post_sampler, uv, 0.0) * frame.hud_opacity;
            m = overlay.rgb + (1.0 - overlay.a) * m;
        }
    }
#ifdef SRGB_OUT
    m = srgb(m);
#endif
    return vec4<f32>(m, 1.0);
}
