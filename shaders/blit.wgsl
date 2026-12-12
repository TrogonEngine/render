// The scissor ends at the bottom right of the panel. Leave the pixels
// above and to its left clear, and read only the active part of the bucket.
#include "blit_pass.wgsl"
#include "fullscreen.wgsl"

@vertex
fn vs_main(@builtin(vertex_index) i: u32) -> @builtin(position) vec4<f32> {
    return fullscreen(i, 0.0);
}

@fragment
fn fs_main(@builtin(position) pos: vec4<f32>) -> @location(0) vec4<f32> {
    let p = pos.xy - blit_rect.origin.xy;
    if (p.x < 0.0 || p.y < 0.0) {
        discard;
    }
    return textureLoad(blit_src, vec2<i32>(p), 0);
}
