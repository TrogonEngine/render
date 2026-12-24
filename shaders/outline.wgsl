// Lines around selected objects (trogon.outline).
//
// The selected instances were drawn into outline_ids and outline_depth at
// the output's size. Every pixel outside an object looks for the closest
// one of the object's pixels within the line's width. Between two outlined
// objects the line of the nearer one is drawn, over the farther one.
#include "frame.wgsl"
#include "fullscreen.wgsl"
#include "outline_pass.wgsl"
#include "overlay_color.wgsl"
#include "overlay_depth.wgsl"

@vertex
fn vs_main(@builtin(vertex_index) i: u32) -> @builtin(position) vec4<f32> {
    return fullscreen(i, 0.0);
}

fn overlay_scene(q: vec2<i32>) -> f32 { return textureLoad(outline_scene, q, 0); }

fn outline_group(p: vec2<i32>) -> u32 {
    let c = vec3<u32>(textureLoad(outline_ids, p, 0).rgb * 255.0 + vec3<f32>(0.5));
    let code = c.x | (c.y << 8u) | (c.z << 16u);
    if (code == 0u) { return 0u; }
    let i = code - 1u - outline_view.range.x;
    if (i >= outline_view.range.y) { return 0u; }
    return outline_groups[i];
}

@fragment
fn fs_main(@builtin(position) pos: vec4<f32>) -> @location(0) vec4<f32> {
    if (any(pos.xy < outline_view.rect.xy) || any(pos.xy > outline_view.rect.zw)) { discard; }
    let p = vec2<i32>(floor(pos.xy));
    let size = vec2<i32>(frame.output_size.xy);
    let own = outline_group(p);
    let own_z = textureLoad(outline_depth, p, 0);
    let radius = i32(outline_view.range.z);
    var best = 0.0;
    var best_z = 0.0;
    var best_group = 0u;
    var best_at = p;
    for (var y = -radius; y <= radius; y++) {
        for (var x = -radius; x <= radius; x++) {
            let q = p + vec2<i32>(x, y);
            if (any(q < vec2<i32>(0)) || any(q >= size)) { continue; }
            let g = outline_group(q);
            if (g == 0u || g == own) { continue; }
            let z = textureLoad(outline_depth, q, 0);
            if (own != 0u && z <= own_z) { continue; }
            let cover = clamp(outline_styles[g - 1u].shape.x + 1.0 - length(vec2<f32>(f32(x), f32(y))), 0.0, 1.0);
            if (cover > best || (cover == best && z > best_z)) {
                best = cover;
                best_z = z;
                best_group = g;
                best_at = q;
            }
        }
    }
    if (best_group == 0u || best <= 0.0) { discard; }
    let style = outline_styles[best_group - 1u];
    var alpha = style.color.a * best;
    if (overlay_hidden(vec2<f32>(best_at) + vec2<f32>(0.5), best_z, 0.01)) {
        alpha *= style.shape.y;
    }
    if (alpha <= 0.0) { discard; }
    return vec4<f32>(overlay_color(style.color.rgb), alpha);
}
