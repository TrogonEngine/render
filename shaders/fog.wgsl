// Exponential height fog (frame.fog, frame.fog_color), shared by the fog
// pass and the particles. Include frame.wgsl first.

// fog_cover is how much of what lies dist metres away along the unit vector
// dir the fog hides. The density exp(-falloff * height) integrates in
// closed form along the ray; frame.fog.x is the density at the camera.
fn fog_cover(dir: vec3<f32>, dist: f32) -> f32 {
    let near = frame.fog.z;
    if (dist <= near) {
        return 0.0;
    }
    let k = frame.fog.y * dir.y;
    let at_near = exp(clamp(-k * near, -40.0, 40.0));
    var path = at_near * (dist - near);
    if (abs(k * (dist - near)) > 1e-3) {
        path = (at_near - exp(clamp(-k * dist, -40.0, 40.0))) / k;
    }
    return min(1.0 - exp(-frame.fog.x * path), frame.fog_color.w);
}

// fog_light is what thick fog sends to the camera along dir.
fn fog_light(dir: vec3<f32>) -> vec3<f32> {
    let toward = max(dot(dir, -frame.sun_dir.xyz), 0.0);
    return frame.fog_color.rgb + frame.sun_color.rgb * (frame.fog.w * pow(toward, 8.0));
}
