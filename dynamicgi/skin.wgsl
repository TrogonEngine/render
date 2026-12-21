// Vertex indices refer both to sparse morph targets and to optional
// live vertex buffers. A triangle retains its slot across tree refits.
struct SkinVertex {
    position: vec3<f32>, vertex: u32,
    joints: vec2<u32>, tip: f32, bend: f32, weights: vec4<f32>,
};
struct SkinTriangle {
    a: SkinVertex, b: SkinVertex, c: SkinVertex,
    slot: u32, model: u32, skinned: u32, stride: u32,
};
struct ActiveMorph {
    first: u32, count: u32, weight: f32, pad: u32,
};
struct Delta {
    offset: vec3<f32>, vertex: u32,
};
@group(0) @binding(0) var<storage, read> records: array<SkinTriangle>;
@group(0) @binding(1) var<storage, read> joints: array<mat4x4<f32>>;
@group(0) @binding(2) var<storage, read_write> triangles: array<Triangle>;
@group(0) @binding(3) var<storage, read> models: array<mat4x4<f32>>;
@group(0) @binding(4) var<storage, read> morphs: array<ActiveMorph>;
@group(0) @binding(5) var<storage, read> deltas: array<Delta>;
@group(0) @binding(6) var<storage, read> positions: array<f32>;

struct WindFrame {
    wind: vec4<f32>,
    wind_phase: vec4<f32>,
    wind_paths: array<vec4<f32>, 4>,
    wind_flows: array<vec4<f32>, 4>,
};
@group(0) @binding(7) var<uniform> frame: WindFrame;

fn morphDelta(vertex: u32, shape: ActiveMorph) -> vec3<f32> {
    var lo = shape.first;
    var hi = lo + shape.count;
    while (lo < hi) {
        let mid = lo + (hi - lo) / 2u;
        let d = deltas[mid];
        if d.vertex == vertex { return d.offset * shape.weight; }
        if d.vertex < vertex { lo = mid + 1u; } else { hi = mid; }
    }
    return vec3<f32>(0.0);
}

fn skin(v: SkinVertex, model: u32, skinned: u32, stride: u32, bend: vec4<f32>) -> vec3<f32> {
    var pos = v.position;
    if stride != 0u {
        let at = v.vertex * stride;
        pos = vec3<f32>(positions[at], positions[at+1u], positions[at+2u]);
    }
    if arrayLength(&morphs) > 1u {
        for (var i = 0u; i < 16u; i++) {
            let shape = morphs[model * 16u + i];
            if shape.weight == 0.0 { break; }
            pos += morphDelta(v.vertex, shape);
        }
    }
    let height = pos.y;
    if skinned != 0u {
        var point = vec3<f32>(0.0);
        var total = 0.0;
        for (var i = 0u; i < 4u; i++) {
            if (v.weights[i] > 0.0) {
                let joint = (v.joints[i / 2u] >> (16u * (i % 2u))) & 65535u;
                point += (joints[joint] * vec4<f32>(pos, 1.0)).xyz * v.weights[i];
                total += v.weights[i];
            }
        }
        pos = point / total;
    }
    let world = models[model] * vec4<f32>(pos, 1.0);
    return wind_position(world, height, v.tip, bend).xyz;
}

@compute @workgroup_size(64)
fn main(@builtin(global_invocation_id) id: vec3<u32>) {
    if (id.x >= arrayLength(&records)) { return; }
    let t = records[id.x];
    let bend = vec4<f32>(t.a.bend, t.b.bend, t.c.bend, t.a.bend + t.b.bend + t.c.bend);
    let a = skin(t.a, t.model, t.skinned, t.stride, bend);
    triangles[t.slot].a = a;
    triangles[t.slot].e1 = skin(t.b, t.model, t.skinned, t.stride, bend) - a;
    triangles[t.slot].e2 = skin(t.c, t.model, t.skinned, t.stride, bend) - a;
}
