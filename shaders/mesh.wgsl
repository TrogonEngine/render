// Vertex input of every mesh pass: the mesh vertex (buffer 0) and the
// instance (buffer 1). clip_position is shared by the depth prepass and
// the opaque pass so both compute exactly the same depth. A vertex shader of
// a MORPHED variant passes its input through morph first.
#ifdef SKINNED
#include "skin.wgsl"
#endif
struct VSIn {
#ifdef SKINNED
    @location(10) joints_in: vec4<f32>,
    @location(11) weights: vec4<f32>,
    @location(12) palette: u32,
#endif
    @location(0) pos: vec3<f32>,
    @location(1) normal: vec3<f32>,
    @location(2) uv: vec2<f32>,
    @location(3) tangent: vec4<f32>,
    @location(4) m0: vec4<f32>,
    @location(5) m1: vec4<f32>,
    @location(6) m2: vec4<f32>,
    @location(7) m3: vec4<f32>,
    @location(8) color: vec4<f32>,
    @location(9) probe: u32,
#ifdef MORPHED
    @location(14) morphs: u32, // first entry of morph_active << 5 | their count
    @builtin(vertex_index) vertex: u32,
#endif
};
#ifdef MORPHED
#include "morph.wgsl"
#endif

fn model_of(in: VSIn) -> mat4x4<f32> {
    let model = mat4x4<f32>(in.m0, in.m1, in.m2, in.m3);
#ifdef SKINNED
    let a = joints[in.palette + u32(in.joints_in.x)] * in.weights.x;
    let b = joints[in.palette + u32(in.joints_in.y)] * in.weights.y;
    let c = joints[in.palette + u32(in.joints_in.z)] * in.weights.z;
    let d = joints[in.palette + u32(in.joints_in.w)] * in.weights.w;
    return model * (a + b + c + d);
#else
    return model;
#endif
}

fn world_position(in: VSIn) -> vec4<f32> {
    return model_of(in) * vec4<f32>(in.pos, 1.0);
}

fn clip_position(in: VSIn) -> vec4<f32> {
    return frame.view_proj * world_position(in);
}
