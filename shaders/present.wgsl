#include "srgb.wgsl"

fn present_scene(pos: vec2<f32>, scene: vec3<f32>) -> vec4<f32> {
    var m = scene;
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
