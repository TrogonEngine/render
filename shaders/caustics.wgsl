// Photons drawn as discs on the surfaces they hit (vs_splat, fs_splat), and
// the accumulated light given the surfaces' colours (vs_main, fs_main).
#include "frame.wgsl"
#include "fullscreen.wgsl"
#include "surface_buffer.wgsl"
#include "caustics_pass.wgsl"
#include "caustics_data.wgsl"

fn caustic_word(i: u32) -> u32 { return caustic_memory[i]; }

struct Splat {
    @builtin(position) clip: vec4<f32>,
    @location(0) @interpolate(flat) centre: vec4<f32>, // w radius
    @location(1) @interpolate(flat) normal: vec3<f32>,
    @location(2) @interpolate(flat) light: vec3<f32>, // at the centre
};

@vertex
fn vs_splat(@builtin(vertex_index) i: u32, @builtin(instance_index) k: u32) -> Splat {
    var out: Splat;
    out.clip = vec4<f32>(2.0, 2.0, 0.0, 1.0);
    let at = CAUSTIC_PHOTONS + 8u * k;
    var radius = caustic_float(at + 7u);
    if (!(radius > 0.0)) { return out; }
    let p = caustic_row(at).xyz;
    let clip = frame.view_proj * vec4<f32>(p, 1.0);
    if (clip.w <= 0.01) { return out; }
    // At least a pixel and a half, and never a large part of the picture.
    let pixel = 2.0 * clip.w / (abs(frame.proj[1].y) * frame.viewport.y);
    radius = clamp(radius * caustic_float(12u), 1.5 * pixel, 40.0 * pixel);
    let n = caustic_normal(caustic_word(at + 6u));
    let t = normalize(cross(n, select(vec3<f32>(0.0, 1.0, 0.0), vec3<f32>(1.0, 0.0, 0.0), abs(n.y) > 0.9)));
    let corner = vec2<f32>(f32(i & 1u), f32((i >> 1u) & 1u)) * 2.0 - 1.0;
    // Seen along its plane a disc needs some width for the pixels' own
    // offsets from the plane.
    let v = normalize(frame.camera_pos.xyz - p);
    out.clip = frame.view_proj * vec4<f32>(p + (t * corner.x + cross(n, t) * corner.y) * (radius + pixel) + v * pixel, 1.0);
    out.centre = vec4<f32>(p, radius);
    out.normal = n;
    // A paraboloid over the disc that integrates to one.
    out.light = vec3<f32>(caustic_float(at + 3u), caustic_float(at + 4u), caustic_float(at + 5u)) * (2.0 / (3.14159265 * radius * radius));
    return out;
}

@fragment
fn fs_splat(in: Splat) -> @location(0) vec4<f32> {
    let px = vec2<i32>(in.clip.xy);
    let depth = textureLoad(caustic_depth, px, 0);
    if (depth <= 0.0) { discard; }
    let ndc = in.clip.xy * frame.viewport.zw * vec2<f32>(2.0, -2.0) + vec2<f32>(-1.0, 1.0);
    let at = frame.inv_view_proj * vec4<f32>(ndc, depth, 1.0);
    let away = at.xyz / at.w - in.centre.xyz;
    let height = dot(away, in.normal);
    let q = (dot(away, away) - height * height) / (in.centre.w * in.centre.w);
    if (q >= 1.0 || abs(height) > 0.6 * in.centre.w + 0.004) { discard; }
    let s = surface_unpack(textureLoad(caustic_surface, px, 0));
    if (!s.valid || dot(s.normal, in.normal) < 0.3) { discard; }
    return vec4<f32>(in.light * (1.0 - q), 1.0);
}

@vertex
fn vs_main(@builtin(vertex_index) i: u32) -> @builtin(position) vec4<f32> {
    return fullscreen(i, 0.0);
}

@fragment
fn fs_main(@builtin(position) pos: vec4<f32>) -> @location(0) vec4<f32> {
    let px = vec2<i32>(pos.xy);
    if (any(px >= caustic_size())) { discard; }
    let s = surface_unpack(textureLoad(caustic_surface, px, 0));
    if (!s.valid) { discard; }
    let at = caustic_at(px, false);
    let here = caustic_float(at + 2u);
    if (here <= 0.0) { discard; }
    // While few frames have accumulated, borrow from the pixels around.
    let mine = unpack2x16float(caustic_word(at + 1u));
    var sum = vec3<f32>(unpack2x16float(caustic_word(at)), mine.x);
    var weight = 1.0;
    let share = 1.0 / max(1.0, 0.25 * mine.y);
    for (var y = -1; y <= 1; y++) {
        for (var x = -1; x <= 1; x++) {
            let q = px + vec2<i32>(x, y);
            if ((x == 0 && y == 0) || any(q < vec2<i32>(0)) || any(q >= caustic_size())) { continue; }
            let i = caustic_at(q, false);
            if (abs(caustic_float(i + 2u) - here) > 0.01 * here) { continue; }
            let w = share * select(0.6, 0.35, x != 0 && y != 0);
            sum += w * vec3<f32>(unpack2x16float(caustic_word(i)), unpack2x16float(caustic_word(i + 1u)).x);
            weight += w;
        }
    }
    // Only the diffuse part of the surface shows them.
    let light = max(sum / weight, vec3<f32>(0.0)) * (caustic_float(13u) * (1.0 - s.metal) * 0.96);
    return vec4<f32>(light * s.albedo, 0.0);
}
