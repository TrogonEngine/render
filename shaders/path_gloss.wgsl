fn path_luma(c: vec3<f32>) -> f32 { return dot(c, vec3<f32>(0.2126, 0.7152, 0.0722)); }

// A fit of the split-sum table (Karis 2014, Physically Based Shading on
// Mobile), for passes with no room to bind the table.
fn path_split_sum(rough: f32, nv: f32) -> vec2<f32> {
    let r = rough * vec4<f32>(-1.0, -0.0275, -0.572, 0.022) + vec4<f32>(1.0, 0.0425, 1.04, -0.04);
    let a = min(r.x * r.x, exp2(-9.28 * nv)) * r.x + r.y;
    return vec2<f32>(-1.04, 1.04) * a + r.zw;
}

// The share of light the GGX lobe regains from a second microfacet.
fn path_gain(f0: vec3<f32>, ab: vec2<f32>) -> vec3<f32> {
    return f0 * (1.0 / clamp(ab.x + ab.y, 0.25, 1.0) - 1.0);
}

// The share of white surroundings the GGX lobe reflects. Tracing divides
// by it and the last stage multiplies with it, so both use this one.
fn path_gloss(f0: vec3<f32>, rough: f32, nv: f32) -> vec3<f32> {
    let ab = path_split_sum(rough, nv);
    return max((f0 * ab.x + ab.y) * (vec3<f32>(1.0) + path_gain(f0, ab)), vec3<f32>(0.001));
}
