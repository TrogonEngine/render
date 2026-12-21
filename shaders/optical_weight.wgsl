// Clamp near full opacity to keep the logarithm finite in a half-float target.
fn optical_weight(rgb: vec3<f32>, opacity: f32) -> vec4<f32> {
    let tau = -log(max(1.0 - clamp(opacity, 0.0, 1.0), 0.0001));
    return vec4<f32>(rgb * tau, tau);
}
