// d points from the light towards the receiver. Keep the basis and face
// order in sync with eachLightFace and upFor in lights.go.
fn local_shadow_face(d: vec3<f32>, spot: vec4<f32>, cutoff: f32) -> u32 {
    var ray = d;
    if (spot.w > 0.5) {
        if (cutoff >= 0.125) { return 0u; }
        let basis = select(vec3<f32>(0,1,0), vec3<f32>(0,0,1), abs(spot.y) > 0.99);
        let right = normalize(cross(spot.xyz, basis));
        let up = cross(right, spot.xyz);
        // Even a fog sample behind a wide spot must stay in its five slots.
        ray = vec3<f32>(dot(d, right), dot(d, up), max(0.0, dot(d, spot.xyz)));
    }
    let a = abs(ray);
    if (a.x >= a.y && a.x >= a.z) {
        return select(1u, 0u, ray.x > 0.0);
    }
    if (a.y >= a.z) {
        return select(3u, 2u, ray.y > 0.0);
    }
    return select(5u, 4u, ray.z > 0.0);
}
