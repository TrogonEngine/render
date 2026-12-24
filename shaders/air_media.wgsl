// The air in front of transparent surfaces and particles, which the passes
// that veil the opaque scene cannot see. Include frame.wgsl and
// lit_pass.wgsl first.

// How much of what lies distance metres away along dir the physical sky's
// air hides. Its density falls off with height.
fn air_cover(dir: vec3<f32>, distance: f32) -> vec3<f32> {
    let k = frame.air_veil.w * dir.y * distance;
    var path = distance;
    if (abs(k) > 1e-4) {
        path *= (1.0 - exp(-clamp(k, -20.0, 20.0))) / k;
    }
    return vec3<f32>(1.0) - exp(-frame.air_veil.rgb * path);
}

// in_air puts the air in front of color, whose coverage is alpha when it is
// premultiplied and 1 otherwise. Far enough away all is as bright as the
// sky there.
fn in_air(color: vec3<f32>, alpha: f32, world: vec3<f32>) -> vec3<f32> {
    if (frame.air_veil.x <= 0.0) { return color; }
    let ray = world - frame.camera_pos.xyz;
    let distance = max(length(ray), 1e-4);
    let dir = ray / distance;
    let toward = normalize(vec3<f32>(dir.x, max(dir.y, 0.03), dir.z));
    let sky = textureSampleLevel(env_specular, clamp_sampler, toward, 0, 2.0).rgb * frame.env.x;
    return mix(color, sky * alpha, air_cover(dir, distance));
}
