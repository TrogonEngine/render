// The channel of a stroke of lightning (god3.bolt): a strip that faces the
// camera for each straight piece. A piece shines by the integral along it of
// a glow that falls with the cube of the distance, so that pieces add up to
// one line without seams.
#include "frame.wgsl"
#include "air_veil.wgsl"

struct BoltOut {
    @builtin(position) pos: vec4<f32>,
    @location(0) at: vec2<f32>, // along the piece and across it, in metres
    @location(1) @interpolate(flat) size: vec2<f32>, // length, half width
    @location(2) @interpolate(flat) light: vec3<f32>,
};

const BOLT_GLOW = 14.0; // widths that the strip shows

@vertex
fn vs_main(@builtin(vertex_index) i: u32, @location(0) a: vec4<f32>, @location(1) b: vec4<f32>, @location(2) light: vec4<f32>) -> BoltOut {
    var corners = array<vec2<f32>, 6>(vec2<f32>(0.0, -1.0), vec2<f32>(1.0, -1.0), vec2<f32>(0.0, 1.0),
                                      vec2<f32>(0.0, 1.0), vec2<f32>(1.0, -1.0), vec2<f32>(1.0, 1.0));
    let q = corners[i];
    let axis = b.xyz - a.xyz;
    let len = max(length(axis), 1e-3);
    let along = axis / len;
    let ray = 0.5 * (a.xyz + b.xyz) - frame.camera_pos.xyz;
    let d = max(length(ray), 1e-3);
    var side = cross(along, ray / d);
    side = side / max(length(side), 1e-3);
    // At least a pixel wide, and dimmer for what that adds.
    let pixel = d * abs(frame.inv_proj[1][1]) * frame.viewport.w;
    let width = max(a.w, 0.8 * pixel);
    let reach = BOLT_GLOW * width;
    let x = mix(-reach, len + reach, q.x);
    var out: BoltOut;
    out.pos = frame.view_proj * vec4<f32>(a.xyz + along * x + side * (q.y * reach), 1.0);
    out.at = vec2<f32>(x, q.y * reach);
    out.size = vec2<f32>(len, width);
    out.light = light.rgb * (a.w / width);
    if (frame.cloud_shade_look.w > 0.0) {
        // The rest of it is inside the cloud, which it lights.
        let deep = 0.03 / max(frame.cloud_shade.w, 1e-9);
        out.light *= 1.0 - smoothstep(0.0, deep, 0.5 * (a.y + b.y) - frame.cloud_shade.z);
    }
    if (frame.air_veil.w != 0.0) { out.light *= vec3<f32>(1.0) - air_cover(ray / d, d); }
    return out;
}

@fragment
fn fs_main(in: BoltOut) -> @location(0) vec4<f32> {
    let w2 = in.size.y * in.size.y;
    let r2 = in.at.y * in.at.y + w2;
    let start = -in.at.x;
    let to = in.size.x - in.at.x;
    let line = 0.5 * (to * inverseSqrt(r2 + to * to) - start * inverseSqrt(r2 + start * start));
    let edge = max(0.0, 1.0 - abs(in.at.y) / (BOLT_GLOW * in.size.y));
    return vec4<f32>(in.light * (line * w2 / r2 * smoothstep(0.0, 0.5, edge)), 0.0);
}
