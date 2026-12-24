// 3D debug lines (trogon.debugdraw).
//
// Each instance is one segment, expanded to a quad of a constant width in
// output pixels. The fragment stage measures the distance to the segment
// for smooth edges and round ends, and tests the line's own depth against
// the view's scene depth.
#include "frame.wgsl"
#include "overlay_color.wgsl"
#include "overlay_depth.wgsl"

@group(1) @binding(0) var scene_depth: texture_depth_2d;

fn overlay_scene(q: vec2<i32>) -> f32 { return textureLoad(scene_depth, q, 0); }

struct LineOut {
    @builtin(position) clip: vec4<f32>,
    @location(0) @interpolate(flat) ends: vec4<f32>,  // both ends in pixels
    @location(1) @interpolate(flat) color: vec4<f32>,
    @location(2) @interpolate(flat) shape: vec4<f32>, // half width, hidden opacity, depth at each end
};

fn line_pixels(c: vec4<f32>) -> vec2<f32> {
    return (c.xy / c.w * vec2<f32>(0.5, -0.5) + vec2<f32>(0.5)) * frame.output_size.xy;
}

@vertex
fn vs_main(@builtin(vertex_index) i: u32, @location(0) a: vec3<f32>, @location(1) b: vec3<f32>,
           @location(2) color: vec4<f32>, @location(3) shape: vec2<f32>) -> LineOut {
    var out: LineOut;
    out.clip = vec4<f32>(2.0, 2.0, 0.0, 1.0); // outside the view
    out.ends = vec4<f32>(0.0);
    out.color = color;
    out.shape = vec4<f32>(0.0);
    var p = frame.view_proj * vec4<f32>(a, 1.0);
    var q = frame.view_proj * vec4<f32>(b, 1.0);
    // Keep the part beyond the near plane, where depth is at most w.
    let dp = p.w - p.z;
    let dq = q.w - q.z;
    if (dp < 0.0 && dq < 0.0) { return out; }
    if (dp < 0.0) { p = mix(p, q, dp / (dp - dq)); }
    if (dq < 0.0) { q = mix(q, p, dq / (dq - dp)); }
    if (p.w <= 0.0 || q.w <= 0.0) { return out; }
    // Overlays follow temporal reconstruction, so remove its jitter.
    p -= vec4<f32>(frame.temporal_jitter.xy * p.w, 0.0, 0.0);
    q -= vec4<f32>(frame.temporal_jitter.xy * q.w, 0.0, 0.0);
    let from = line_pixels(p);
    let to = line_pixels(q);
    let span = to - from;
    let size = length(span);
    let along = select(vec2<f32>(1.0, 0.0), span / max(size, 0.000001), size > 0.0001);
    let side = vec2<f32>(-along.y, along.x);
    let grow = 0.5 * shape.x + 1.0;
    let far_end = i == 1u || i == 4u || i == 5u;
    let left = i == 2u || i == 3u || i == 5u;
    let at = select(from - along * grow, to + along * grow, far_end) + side * select(-grow, grow, left);
    let ndc = (at / frame.output_size.xy - vec2<f32>(0.5)) * vec2<f32>(2.0, -2.0);
    out.clip = vec4<f32>(ndc, 0.0, 1.0);
    out.ends = vec4<f32>(from, to);
    out.shape = vec4<f32>(0.5 * shape.x, shape.y, p.z / p.w, q.z / q.w);
    return out;
}

@fragment
fn fs_main(in: LineOut) -> @location(0) vec4<f32> {
    let pos = in.clip.xy;
    let span = in.ends.zw - in.ends.xy;
    let t = clamp(dot(pos - in.ends.xy, span) / max(dot(span, span), 0.000001), 0.0, 1.0);
    let away = distance(pos, in.ends.xy + span * t);
    var alpha = in.color.a * clamp(in.shape.x + 0.5 - away, 0.0, 1.0);
    // Reverse-Z depth is linear across the screen along a straight line.
    let z = mix(in.shape.z, in.shape.w, t);
    if (overlay_hidden(pos, z, 0.002)) { alpha *= in.shape.y; }
    if (alpha <= 0.0) { discard; }
    return vec4<f32>(overlay_color(in.color.rgb), alpha);
}
