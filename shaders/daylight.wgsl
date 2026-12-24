// Shared by the sky and aerial perspective so land fades into the same
// sunlit horizon even when the game uses custom opaque materials.
fn daylight_horizon(mu: f32) -> vec3<f32> {
    let tint = mix(vec3<f32>(0.68,0.37,0.10), vec3<f32>(0.16,0.23,0.36), frame.horizon.w);
    return frame.horizon.rgb + frame.sun_color.rgb * tint*pow(mu,10.0);
}
