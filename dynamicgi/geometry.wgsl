struct Node {
    lo: vec3<f32>, escape: u32,
    hi: vec3<f32>, count: u32,
    ids: vec4<u32>,
};
struct Triangle {
    a: vec3<f32>, source: u32, e1: vec3<f32>, material: u32, e2: vec3<f32>, uv: u32,
    albedo: vec3<f32>, opacity: f32, emission: vec3<f32>, cutoff: f32,
};
