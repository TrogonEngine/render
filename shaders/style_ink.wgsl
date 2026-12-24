// Ink: lines around shapes and on creases, and hatching in the shade.
#include "frame.wgsl"
#include "post_pass.wgsl"
#include "style_pass.wgsl"
#include "style_color.wgsl"
#include "fullscreen.wgsl"

@vertex
fn vs_main(@builtin(vertex_index) i: u32) -> @builtin(position) vec4<f32> {
    return fullscreen(i, 0.0);
}

fn depth_at(p: vec2<i32>) -> f32 {
    return textureLoad(fog_depth, clamp(p, vec2<i32>(0), vec2<i32>(frame.viewport.xy) - 1), 0);
}

fn flat_projection() -> bool { return frame.proj[3][3] > 0.5; }

// view_normal is the normal of the surface whose depth is d at ndc and changes
// by slope for a pixel to the right and down. Depth is linear on a plane, in
// both projections, so this is exact for one at any angle.
fn view_normal(ndc: vec2<f32>, d: f32, slope: vec2<f32>) -> vec3<f32> {
    let g = slope * vec2<f32>(frame.viewport.x, -frame.viewport.y) * 0.5;
    let scale = vec2<f32>(frame.proj[0][0], frame.proj[1][1]);
    if (flat_projection()) { return normalize(vec3<f32>(-g / frame.proj[2][2] * scale, 1.0)); }
    return normalize(vec3<f32>(-g * scale, d - dot(g, ndc)));
}

@fragment
fn fs_edges(@builtin(position) pos: vec4<f32>) -> @location(0) vec4<f32> {
    let p = vec2<i32>(pos.xy);
    let d = depth_at(p);
    if (d <= 0.0) { return vec4<f32>(0.0); }
    let ndc = vec2<f32>(pos.x * frame.viewport.z * 2.0 - 1.0, 1.0 - pos.y * frame.viewport.w * 2.0);
    let l = depth_at(p - vec2<i32>(1, 0));
    let r = depth_at(p + vec2<i32>(1, 0));
    let u = depth_at(p - vec2<i32>(0, 1));
    let b = depth_at(p + vec2<i32>(0, 1));
    // How far depth bends away from a plane, in widths of a pixel there. Only
    // the nearer side of a step is above it, so a line is one pixel wide.
    let pixel = 2.0 / (abs(frame.proj[1][1]) * frame.viewport.y);
    var unit = d * pixel;
    if (flat_projection()) { unit = abs(frame.proj[2][2]) * pixel; }
    let bend = vec2<f32>(2.0 * d - l - r, 2.0 * d - u - b) / unit;
    var line = smoothstep(5.0, 10.0, max(bend.x, bend.y));
    if (style.ink.w < 3.0 && max(abs(bend.x), abs(bend.y)) < 7.0) {
        let a0 = view_normal(ndc, d, vec2<f32>(d - l, d - u));
        let a1 = view_normal(ndc, d, vec2<f32>(r - d, b - d));
        let b0 = view_normal(ndc, d, vec2<f32>(r - d, d - u));
        let b1 = view_normal(ndc, d, vec2<f32>(d - l, b - d));
        let angle = acos(clamp(min(dot(a0, a1), dot(b0, b1)), -1.0, 1.0));
        line = max(line, 0.8 * smoothstep(style.ink.w * 0.8, style.ink.w * 1.2, angle));
    }
    if (style.ink_look.z > 0.0) {
        let far = lens_far(ndc, d);
        line *= 1.0 - smoothstep(0.6, 1.0, far / style.ink_look.z);
    }
    return vec4<f32>(line, 0.0, 0.0, 1.0);
}

fn lens_far(ndc: vec2<f32>, d: f32) -> f32 {
    let v = frame.inv_proj * vec4<f32>(ndc, d, 1.0);
    return length(v.xyz / v.w);
}

fn world_at(ndc: vec2<f32>, d: f32) -> vec3<f32> {
    let w = frame.inv_view_proj * vec4<f32>(ndc, max(d, 1e-9), 1.0);
    return w.xyz / w.w;
}

// strokes is the ink of lines across h, which changes by g for a pixel. Their
// distance is a power of two in the world, so that they stay where they are.
// Every second one thins out as the surface goes away.
fn strokes(h: f32, g: f32, width: f32) -> f32 {
    let level = log2(max(g, 1e-9) * style.ink_look.x);
    let cell = exp2(floor(level));
    let x = h / (2.0 * cell);
    let even = 2.0 * abs(x - round(x));
    let pixels = cell / max(g, 1e-9);
    let thin = width * (1.0 - fract(level));
    let a = clamp(width * 0.5 + 0.5 - even * pixels, 0.0, 1.0) * min(width, 1.0);
    let b = clamp(thin * 0.5 + 0.5 - (1.0 - even) * pixels, 0.0, 1.0) * min(thin, 1.0);
    return max(a, b);
}

// hatch draws up to three layers of strokes on the plane with coordinates q,
// by how dark the picture is.
fn hatch(q: vec2<f32>, qx: vec2<f32>, qy: vec2<f32>, dark: vec3<f32>, width: f32) -> f32 {
    let a = vec2<f32>(0.70710678, 0.70710678);
    let b = vec2<f32>(0.70710678, -0.70710678);
    let c = vec2<f32>(0.25881905, 0.96592583);
    var paper = 1.0;
    if (dark.x > 0.0) { paper *= 1.0 - strokes(dot(q, a), length(vec2<f32>(dot(qx, a), dot(qy, a))), width * dark.x); }
    if (dark.y > 0.0) { paper *= 1.0 - strokes(dot(q, b), length(vec2<f32>(dot(qx, b), dot(qy, b))), width * dark.y); }
    if (dark.z > 0.0) { paper *= 1.0 - strokes(dot(q, c), length(vec2<f32>(dot(qx, c), dot(qy, c))), width * dark.z); }
    return 1.0 - paper;
}

fn hatching(uv: vec2<f32>, shade: f32, size: vec2<f32>) -> f32 {
    let dark = 1.0 - smoothstep(vec3<f32>(0.40, 0.22, 0.08), vec3<f32>(0.72, 0.46, 0.24), vec3<f32>(shade));
    if (dark.x <= 0.0) { return 0.0; }
    let p = vec2<i32>(uv * frame.viewport.xy);
    let d = depth_at(p);
    if (d <= 0.0) { return 0.0; }
    let l = d - depth_at(p - vec2<i32>(1, 0));
    let r = depth_at(p + vec2<i32>(1, 0)) - d;
    let u = d - depth_at(p - vec2<i32>(0, 1));
    let b = depth_at(p + vec2<i32>(0, 1)) - d;
    // The neighbours on the same surface are the ones that differ less.
    let slope = vec2<f32>(select(r, l, abs(l) < abs(r)), select(b, u, abs(u) < abs(b)));
    // Its plane goes on between the pixels of the scene.
    let middle = (vec2<f32>(p) + 0.5) * frame.viewport.zw;
    let at = d + dot(slope, (uv - middle) * frame.viewport.xy);
    let ndc = vec2<f32>(uv.x * 2.0 - 1.0, 1.0 - uv.y * 2.0);
    let step = frame.viewport.xy / size; // pixels of the scene in one of the picture
    let n = abs((vec4<f32>(view_normal(ndc, d, slope), 0.0) * frame.view).xyz);
    let w = world_at(ndc, at);
    let wx = world_at(ndc + vec2<f32>(2.0 / size.x, 0.0), at + slope.x * step.x) - w;
    let wy = world_at(ndc - vec2<f32>(0.0, 2.0 / size.y), at + slope.y * step.y) - w;
    var side = n * n * n;
    side *= side;
    side /= side.x + side.y + side.z;
    let width = max(style.ink.z * 0.8, 0.5);
    var ink = 0.0;
    if (side.x > 0.04) { ink += side.x * hatch(w.zy, wx.zy, wy.zy, dark, width); }
    if (side.y > 0.04) { ink += side.y * hatch(w.xz, wx.xz, wy.xz, dark, width); }
    if (side.z > 0.04) { ink += side.z * hatch(w.xy, wx.xy, wy.xy, dark, width); }
    if (style.ink_look.z > 0.0) { ink *= 1.0 - smoothstep(0.6, 1.0, lens_far(ndc, d) / style.ink_look.z); }
    return ink;
}

fn lines(uv: vec2<f32>, size: vec2<f32>) -> f32 {
    let q = uv * frame.viewport.xy;
    let scale = size * frame.viewport.zw;
    let reach = min(vec2<i32>(ceil((style.ink.z * 0.5 + 0.5) / scale - 0.5)), vec2<i32>(8));
    let last = vec2<i32>(frame.viewport.xy) - 1;
    let base = vec2<i32>(floor(q));
    var ink = 0.0;
    for (var y = -reach.y; y <= reach.y; y = y + 1) {
        for (var x = -reach.x; x <= reach.x; x = x + 1) {
            let t = base + vec2<i32>(x, y);
            if (any(t < vec2<i32>(0)) || any(t > last)) { continue; }
            let e = textureLoad(style_edges, t, 0).x;
            if (e <= ink) { continue; }
            let away = length((vec2<f32>(t) + 0.5 - q) * scale);
            ink = max(ink, e * clamp(style.ink.z * 0.5 + 0.5 - away, 0.0, 1.0));
        }
    }
    return ink;
}

@fragment
fn fs_ink(@builtin(position) pos: vec4<f32>) -> @location(0) vec4<f32> {
    var c = style_decode(textureLoad(style_picture, vec2<i32>(pos.xy), 0).rgb);
    let size = 1.0 / style.size.xy;
    var uv = pos.xy * style.size.xy;
    if (style.info.x == 0u) { uv = reconstruction_uv(uv); }
    let paper = style_paper();
    let shade = sqrt(max(dot(c, vec3<f32>(0.2126, 0.7152, 0.0722)), 0.0) / paper);
    c = mix(c, vec3<f32>(paper), style.ink_look.y);
    var ink = 0.0;
    if (style.ink.x > 0.0) { ink = style.ink.x * lines(uv, size); }
    if (style.ink.y > 0.0) { ink = max(ink, style.ink.y * 0.9 * hatching(uv, shade, size)); }
    return style_encode(mix(c, style.ink_color.rgb * paper, ink));
}
