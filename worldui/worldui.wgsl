// World-space game UI (trogon.worldui and trogon.worldui.probe).
//
// trogon.worldui draws a panel: a parallelogram centre ± right ± up whose
// image is read texel for texel (nearest, no filtering), so every drawn
// pixel shows exactly one texel. It draws after tone mapping and tests
// its own depth against the view's scene depth, so geometry in front of
// the panel hides it. Feature key: LINEAR_OUT decodes the image's sRGB
// colour for outputs that encode sRGB themselves.
//
// trogon.worldui.probe writes the scene depth under one pixel to a 1x1
// RGBA8 target, as the four bytes of its f32 bits, for pointer input to
// test against the same depth the panel is drawn against.

#include "frame.wgsl"

@group(1) @binding(0) var scene_depth: texture_depth_2d;

// scene_z is the reverse-Z scene depth under output pixel p. The depth
// target is at the internal resolution; the output may be larger.
fn scene_z(p: vec2<f32>) -> f32 {
    let last = vec2<i32>(frame.viewport.xy) - vec2<i32>(1);
    let q = clamp(vec2<i32>(floor(p) * frame.viewport.xy * frame.output_size.zw), vec2<i32>(0), last);
    return textureLoad(scene_depth, q, 0);
}

@group(2) @binding(0) var panel: texture_2d<f32>;

struct PanelOut {
    @builtin(position) clip: vec4<f32>,
    @location(0) uv: vec2<f32>,
};

@vertex
fn vs_panel(@builtin(vertex_index) i: u32, @location(0) center: vec3<f32>,
            @location(1) right: vec3<f32>, @location(2) up: vec3<f32>) -> PanelOut {
    var corner = vec2<f32>(-1.0, -1.0);
    if (i == 1u || i == 4u || i == 5u) { corner.x = 1.0; }
    if (i == 2u || i == 3u || i == 5u) { corner.y = 1.0; }
    var out: PanelOut;
    out.clip = frame.view_proj * vec4<f32>(center + right * corner.x + up * corner.y, 1.0);
    out.uv = vec2<f32>(0.5 + 0.5 * corner.x, 0.5 - 0.5 * corner.y);
    return out;
}

fn linear(c: vec3<f32>) -> vec3<f32> {
    let lo = c / 12.92;
    let hi = pow((c + vec3<f32>(0.055)) / 1.055, vec3<f32>(2.4));
    return select(hi, lo, c <= vec3<f32>(0.04045));
}

@fragment
fn fs_panel(in: PanelOut) -> @location(0) vec4<f32> {
    if (in.clip.z < scene_z(in.clip.xy)) {
        discard; // reverse-Z: the scene is nearer
    }
    let size = vec2<i32>(textureDimensions(panel));
    let t = clamp(vec2<i32>(floor(in.uv * vec2<f32>(size))), vec2<i32>(0), size - vec2<i32>(1));
    let c = textureLoad(panel, t, 0);
    if (c.a <= 0.0) {
        discard;
    }
    var rgb = c.rgb / c.a; // the image is premultiplied
#ifdef LINEAR_OUT
    rgb = linear(rgb);
#endif
    return vec4<f32>(rgb, c.a);
}

struct ProbeOut {
    @builtin(position) clip: vec4<f32>,
    @location(0) @interpolate(flat) at: vec2<f32>,
};

@vertex
fn vs_probe(@builtin(vertex_index) i: u32, @location(0) at: vec2<f32>) -> ProbeOut {
    var out: ProbeOut;
    out.clip = vec4<f32>(f32(i & 1u) * 4.0 - 1.0, f32(i >> 1u) * 4.0 - 1.0, 0.0, 1.0);
    out.at = at;
    return out;
}

@fragment
fn fs_probe(in: ProbeOut) -> @location(0) vec4<f32> {
    let b = bitcast<u32>(scene_z(in.at));
    return vec4<f32>(f32(b & 0xffu), f32((b >> 8u) & 0xffu), f32((b >> 16u) & 0xffu), f32(b >> 24u)) / 255.0;
}
