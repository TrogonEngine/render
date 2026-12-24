#include "srgb.wgsl"
#include "pq.wgsl"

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
