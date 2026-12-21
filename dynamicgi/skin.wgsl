// Positions include active morph targets. Two spare words select the
// triangle in packet order and its actor's compact model slot.
struct SkinVertex {
    position: vec3<f32>, slot: u32,
    joints: vec4<u32>, weights: vec4<f32>,
};
struct SkinTriangle {
    a: SkinVertex, b: SkinVertex, c: SkinVertex,
};
@group(0) @binding(0) var<storage, read> records: array<SkinTriangle>;
@group(0) @binding(1) var<storage, read> joints: array<mat4x4<f32>>;
@group(0) @binding(2) var<storage, read_write> triangles: array<Triangle>;
@group(0) @binding(3) var<storage, read> models: array<mat4x4<f32>>;

fn skin(v: SkinVertex, model: mat4x4<f32>) -> vec3<f32> {
    var point = vec3<f32>(0.0);
    var total = 0.0;
    for (var i = 0u; i < 4u; i++) {
        if (v.weights[i] > 0.0) {
            point += (joints[v.joints[i]] * vec4<f32>(v.position, 1.0)).xyz * v.weights[i];
            total += v.weights[i];
        }
    }
    return (model * vec4<f32>(point / total, 1.0)).xyz;
}

@compute @workgroup_size(64)
fn main(@builtin(global_invocation_id) id: vec3<u32>) {
    if (id.x >= arrayLength(&records)) { return; }
    let t = records[id.x];
    let slot = t.a.slot;
    let model = models[t.b.slot];
    let a = skin(t.a, model);
    triangles[slot].a = a;
    triangles[slot].e1 = skin(t.b, model) - a;
    triangles[slot].e2 = skin(t.c, model) - a;
}
