// Counts how much hair and skin lies in each cell of a hair volume (hair.go).
// The skin and morph math is that of the rasterizer.
#include "mesh_input.wgsl"

struct HairPose {
    x: vec4<f32>, // rows from the mesh to the cells
    y: vec4<f32>,
    z: vec4<f32>,
    pose: vec4<u32>, // triangles, palette + 1, morph state, words of a vertex before its skin
    amount: vec4<f32>, // light that a cell's face of triangles stops, 1 for solid things, cells a side, triangles that one stands for
}
@group(0) @binding(3) var<storage, read> vertices: array<f32>;
@group(0) @binding(4) var<storage, read> corners: array<u32>;
@group(0) @binding(5) var<storage, read_write> grid: array<atomic<u32>>;
@group(0) @binding(6) var<uniform> body: HairPose;

fn load4(i: u32) -> vec4<f32> {
    return vec4<f32>(vertices[i], vertices[i+1u], vertices[i+2u], vertices[i+3u]);
}

fn place(vertex: u32) -> vec3<f32> {
    var v: VSIn;
    v.vertex = vertex;
    let start = vertex * (body.pose.w + select(0u, 8u, body.pose.y != 0u));
    v.pos = load4(start).xyz;
    v.normal = load4(start+3u).xyz;
    if (body.pose.z != 0u) {
        v.morphs = body.pose.z;
        v = morph(v);
    }
    if (body.pose.y != 0u) {
        v.joints_in = load4(start+body.pose.w);
        v.weights = load4(start+body.pose.w+4u);
        v.palette = body.pose.y-1u;
        v.m0 = vec4<f32>(1.0,0.0,0.0,0.0);
        v.m1 = vec4<f32>(0.0,1.0,0.0,0.0);
        v.m2 = vec4<f32>(0.0,0.0,1.0,0.0);
        v.m3 = vec4<f32>(0.0,0.0,0.0,1.0);
        v.pos = (model_of(v) * vec4<f32>(v.pos, 1.0)).xyz;
    }
    let p = vec4<f32>(v.pos, 1.0);
    return vec3<f32>(dot(body.x,p), dot(body.y,p), dot(body.z,p));
}

fn put(c: vec3<i32>, channel: u32, amount: f32) {
    let side = i32(body.amount.z);
    if (any(c < vec3<i32>(0)) || any(c >= vec3<i32>(side)) || amount <= 0.0) { return; }
    atomicAdd(&grid[2u*u32(c.x+side*(c.y+side*c.z))+channel], u32(min(amount,64.0)*65536.0+0.5));
}

@compute @workgroup_size(64)
fn cs_hair_splat(@builtin(global_invocation_id) id: vec3<u32>) {
    if (id.x >= body.pose.x) { return; }
    // Of dense hair one triangle in every few is enough, always the same.
    let stride = u32(body.amount.w);
    let k = 3u*(id.x*stride+(id.x*0x9e3779b1u>>8u)%stride);
    let a = place(corners[k]);
    let b = place(corners[k+1u]);
    let c = place(corners[k+2u]);
    if (any(max(max(a,b),c) < vec3<f32>(0.0)) || any(min(min(a,b),c) > vec3<f32>(body.amount.z))) { return; }
    let area = 0.5*length(cross(b-a,c-a));
    // Samples lie closer than the cells, along thin triangles as well.
    let longest = sqrt(max(dot(b-a,b-a),max(dot(c-a,c-a),dot(c-b,c-b))));
    let count = u32(clamp(ceil(max(area*4.0,longest*2.0-0.5)),1.0,256.0));
    let share = body.amount.x*body.amount.w*area/f32(count);
    for (var i = 0u; i < count; i++) {
        // The R2 sequence covers a triangle evenly.
        var uv = fract(vec2<f32>(0.5)+f32(i)*vec2<f32>(0.7548776662,0.5698402910));
        if (uv.x+uv.y > 1.0) { uv = vec2<f32>(1.0)-uv; }
        let p = select(a+(b-a)*uv.x+(c-a)*uv.y, (a+b+c)/3.0, count == 1u);
        if (body.amount.y > 0.0) {
            put(vec3<i32>(floor(p)),1u,share);
            continue;
        }
        let first = floor(p-0.5);
        let f = p-0.5-first;
        for (var k = 0u; k < 8u; k++) {
            let o = vec3<f32>(f32(k&1u),f32(k>>1u&1u),f32(k>>2u));
            let w = mix(vec3<f32>(1.0)-f,f,o);
            put(vec3<i32>(first+o),0u,share*w.x*w.y*w.z);
        }
    }
}
