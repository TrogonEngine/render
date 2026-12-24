#include "mesh_input.wgsl"
#include "material.wgsl"
#include "wind.wgsl"
#include "grass.wgsl"

fn world_position(in: VSIn) -> vec4<f32> {
    let model = model_of(in);
    let world = model * vec4<f32>(in.pos, 1.0);
    let place = wind_position(world,in.pos.y,in.uv.y,material.wind_bend);
    if (material.push.x <= 0.0 || frame.grass_info.z == 0u) { return place; }
    return place+vec4<f32>(grass_lean(grass_at(world.xz,frame.grass_area.xy).xy,in.pos.y*length(model[1].xyz)),0.0);
}

// material_uv is the UV set a material texture samples: uv1 when bit slot
// of material.uv_sets.x is set (0 base colour, 1 metallic-roughness,
// 2 normal, 3 occlusion, 4 emissive), else uv.
fn material_uv(uv: vec2<f32>, uv1: vec2<f32>, slot: u32) -> vec2<f32> {
    return select(uv, uv1, (material.uv_sets.x & (1u << slot)) != 0u);
}

fn clip_position(in: VSIn) -> vec4<f32> {
    return frame.view_proj * world_position(in);
}

fn cell_rank(pos: vec2<f32>) -> f32 {
    return fract(52.982 * fract(dot(floor(pos), vec2<f32>(0.06711, 0.00584))));
}

// Each pixel belongs to exactly one side of a transition, even where
// the two surfaces overlap. The pattern stays fixed across frames.
fn cell_hidden(pos: vec2<f32>, fade: f32) -> bool {
    if (fade == 0.0) { return false; }
    let rank = cell_rank(pos);
    return select((rank < fade), (rank >= -fade), fade < 0.0);
}

// impostor turns a vertex of a baked picture (material.uv_sets.w bit 16)
// into the corner of a quad seen by the eye of view_proj, in object space.
// A mesh made by BakeImpostor holds its centre in pos, the corner and the
// radius in normal, and the pictures per side in uv.x. Every pass that
// shares a matrix picks the same picture, so their depths agree.
fn impostor(raw: VSIn, view_proj: mat4x4<f32>) -> VSIn {
    var out = raw;
#ifndef SKINNED
    if ((material.uv_sets.w & 16u) == 0u) { return out; }
    let rows = transpose(view_proj * model_of(raw));
    // The eye is the point all three rows send to zero. It is a direction
    // for an orthographic view, such as the sun's shadow maps.
    let x = rows[0];
    let y = rows[1];
    let w = rows[3];
    let eye = vec3<f32>(dot(x.yzw, cross(y.yzw, w.yzw)), -dot(x.xzw, cross(y.xzw, w.xzw)), dot(x.xyw, cross(y.xyw, w.xyw)));
    let scale = -dot(x.xyz, cross(y.xyz, w.xyz));
    var to_eye = eye * select(-1.0, 1.0, dot(rows[2].xyz, eye) > 0.0);
    if (any(w.xyz != vec3<f32>(0.0))) {
        to_eye = (eye - raw.pos * scale) * select(-1.0, 1.0, scale > 0.0);
    }
    // The nearest picture on a hemisphere folded into a square. From
    // below, the pictures taken at the horizon stand in.
    let flat = vec3<f32>(to_eye.x, max(to_eye.y, 0.0), to_eye.z);
    let p = flat.xz / max(abs(flat.x) + flat.y + abs(flat.z), 1e-30);
    let last = raw.uv.x - 1.0;
    let cell = clamp(round((vec2<f32>(p.x + p.y, p.x - p.y) * 0.5 + 0.5) * last), vec2<f32>(0.0), vec2<f32>(last));
    let q = cell / last * 2.0 - 1.0;
    let ground = vec2<f32>(q.x + q.y, q.x - q.y) * 0.5;
    let facing = normalize(vec3<f32>(ground.x, 1.0 - abs(ground.x) - abs(ground.y), ground.y));
    var right = vec3<f32>(1.0, 0.0, 0.0);
    if (facing.y < 0.9999) { right = normalize(vec3<f32>(facing.z, 0.0, -facing.x)); }
    let up = cross(facing, right);
    let corner = raw.normal.xy;
    out.pos = raw.pos + (right * corner.x + up * corner.y) * raw.normal.z;
    out.normal = facing;
    out.tangent = vec4<f32>(right * raw.normal.z, 1.0);
    out.uv = (cell + 0.5 + vec2<f32>(corner.x, -corner.y) * 0.5) / raw.uv.x;
#endif
    return out;
}
