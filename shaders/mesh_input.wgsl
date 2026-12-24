// Vertex input of every mesh pass: the mesh vertex (buffer 0) and the
// instance (buffer 1). clip_position is shared by the depth prepass and
// the opaque pass so both compute exactly the same depth.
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
    @location(14) fade: f32,
#ifdef MORPHED
    @location(15) morphs: u32,
    @builtin(vertex_index) vertex: u32,
#endif
};

#ifdef MORPHED
#include "morph.wgsl"
#endif

#ifdef TROGON_VERTEX_EXTRA
// The extra attributes of a mesh with a second UV set and vertex colours
// (vertex layout 1): the UV set's two floats, then the colour as two
// pack2x16unorm words.
fn extra_uv1(extra: vec4<u32>) -> vec2<f32> {
    return bitcast<vec2<f32>>(extra.xy);
}

fn extra_color(extra: vec4<u32>) -> vec4<f32> {
    return vec4<f32>(unpack2x16unorm(extra.z), unpack2x16unorm(extra.w));
}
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

// Inverse-transpose direction without a matrix inverse. The fourth
// component flips the bitangent on mirrored instances. Normalize after
// interpolation, just as for the tangent. Handle collapsed axes safely.
fn surface_normal(model: mat4x4<f32>, normal: vec3<f32>) -> vec4<f32> {
    let x = model[0].xyz;
    let y = model[1].xyz;
    let z = model[2].xyz;
    let yz = cross(y,z);
    let orientation = select(1.0,-1.0,dot(x,yz)<0.0);
    let n = orientation*(yz*normal.x+cross(z,x)*normal.y+cross(x,y)*normal.z);
    return vec4<f32>(select(normal,n,dot(n,n)>1e-30),orientation);
}
