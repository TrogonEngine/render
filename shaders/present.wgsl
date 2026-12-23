#include "srgb.wgsl"

// Input is linear Rec.709 at 80 nits/unit, including the composited HUD.
// Convert primaries before applying the absolute ST 2084 transfer.
fn hdr10_pq(c: vec3<f32>) -> vec3<f32> {
    let rgb = vec3<f32>(
        dot(c,vec3<f32>(0.627404,0.329283,0.043313)),
        dot(c,vec3<f32>(0.069097,0.919540,0.011363)),
        dot(c,vec3<f32>(0.016391,0.088013,0.895596)));
    let p = pow(clamp(rgb*0.008,vec3<f32>(0.0),vec3<f32>(1.0)),vec3<f32>(0.1593017578125));
    return pow((0.8359375+18.8515625*p)/(1.0+18.6875*p),vec3<f32>(78.84375));
}

fn present_scene(pos: vec2<f32>, scene: vec3<f32>) -> vec4<f32> {
    let output_scale=select(1.0,frame.display.y,frame.display.y>0.0);
    let overlay_scale=select(1.0,frame.display.z,frame.display.y>0.0);
    var m = scene*output_scale;
    // Composite in display-linear space. Filtering opaque pixels next
    // to transparent black gives premultiplied colour at the edges.
    if (frame.hud.z > 0.0 && frame.hud_opacity > 0.0) {
        let uv = (pos.xy - frame.hud.xy) * frame.hud.zw;
        if (uv.x >= 0.0 && uv.y >= 0.0 && uv.x < 1.0 && uv.y < 1.0) {
            let overlay = textureSampleLevel(prompt, post_sampler, uv, 0.0) * frame.hud_opacity;
            m = overlay.rgb*overlay_scale + (1.0 - overlay.a) * m;
        }
    }
    if frame.display.w>0.0 {return vec4<f32>(hdr10_pq(m),1.0);}
#ifdef SRGB_OUT
    m = srgb(m);
#endif
    return vec4<f32>(m, 1.0);
}
