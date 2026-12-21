// Share the quantized morph decoder and skin math with rasterization.
#include "mesh_input.wgsl"

@group(0) @binding(3) var<storage, read> vertices: array<f32>;
@group(0) @binding(4) var<storage, read> corners: array<u32>;
@group(0) @binding(5) var<storage, read_write> triangles: array<vec4<u32>>;
struct RayPose {
    params: vec4<u32>,
    model: mat4x4<f32>,
    inverse_model: mat4x4<f32>,
    bend: vec4<f32>,
    wind: vec4<f32>,
    wind_phase: vec4<f32>,
    wind_paths: array<vec4<f32>,4>,
    wind_flows: array<vec4<f32>,4>,
}
@group(0) @binding(6) var<uniform> frame: RayPose;
#include "wind.wgsl"

fn oct_normal(normal: vec3<f32>) -> u32 {
    let norm = dot(abs(normal), vec3<f32>(1.0));
    if (norm == 0.0) { return 0u; }
    var xy = normal.xy / norm;
    if (normal.z < 0.0) {
        let signs = select(vec2<f32>(1.0), vec2<f32>(-1.0), xy < vec2<f32>(0.0));
        xy = (vec2<f32>(1.0) - abs(xy.yx)) * signs;
    }
    return pack2x16snorm(xy);
}

fn load4(i: u32) -> vec4<f32> {
    return vec4<f32>(vertices[i], vertices[i+1u], vertices[i+2u], vertices[i+3u]);
}

@compute @workgroup_size(64)
fn cs_deform(@builtin(global_invocation_id) id: vec3<u32>) {
    let pose = frame.params;
    if (id.x >= (pose.y & 0x7fffffffu)) { return; }
    var v: VSIn;
    v.vertex = corners[id.x];
    let extra = select(0u, 4u, (pose.y >> 31u) != 0u);
    let start = v.vertex * (select(12u, 20u, pose.z != 0u) + extra);
    v.pos = load4(start).xyz;
    v.normal = load4(start+3u).xyz;
    if (pose.w != 0u) {
        v.morphs = pose.w;
        v = morph(v);
    }
    let height = v.pos.y;
    if (pose.z != 0u) {
        v.joints_in = load4(start+12u+extra);
        v.weights = load4(start+16u+extra);
        v.palette = pose.z-1u;
        v.m0 = vec4<f32>(1.0,0.0,0.0,0.0);
        v.m1 = vec4<f32>(0.0,1.0,0.0,0.0);
        v.m2 = vec4<f32>(0.0,0.0,1.0,0.0);
        v.m3 = vec4<f32>(0.0,0.0,0.0,1.0);
        let skin = model_of(v);
        v.pos = (skin * vec4<f32>(v.pos, 1.0)).xyz;
        v.normal = surface_normal(skin, v.normal).xyz;
    }
    if (frame.bend.w > 0.0 && frame.wind_phase.w != 0.0) {
        let world = frame.model * vec4<f32>(v.pos, 1.0);
        let bent = wind_position(world, height, vertices[start+7u], frame.bend);
        v.pos = (frame.inverse_model * bent).xyz;
    }
    triangles[pose.x + id.x] = vec4<u32>(bitcast<vec3<u32>>(v.pos), oct_normal(v.normal));
}
