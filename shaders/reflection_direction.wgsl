// WGSL reflect for normalized surface normals. The direct DXIL writer
// supports dot and vector arithmetic but cannot lower reflect itself.
fn reflected_direction(incident: vec3<f32>, normal: vec3<f32>) -> vec3<f32> {
    return incident - (2.0 * dot(normal, incident)) * normal;
}
