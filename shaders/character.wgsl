// Trace from the front of the cornea to a recessed iris. The tangent
// plane of the disk spans one UV square. The outer rim stays fixed at
// the limbus so orbiting the camera never pulls in the repeated texture.
fn iris_uv(uv: vec2<f32>, normal: vec3<f32>, tangent: vec4<f32>, world: vec3<f32>, depth: f32) -> vec2<f32> {
    let n = normalize(normal);
    let axis = tangent.xyz - n*dot(n,tangent.xyz);
    let t = axis * inverseSqrt(max(dot(axis,axis),1e-16));
    let b = cross(n,t)*tangent.w;
    let view = normalize(frame.camera_pos.xyz-world);
    // Snell refraction from air through the aqueous chamber.
    let across = vec2<f32>(dot(view,t),dot(view,b)) / 1.336;
    let along = sqrt(max(1.0-dot(across,across),1e-5));
    let radius = length(uv-0.5)*2.0;
    let shift = (1.0-smoothstep(0.65,1.0,radius))*depth;
    let disk = uv - 0.5 - across*(shift/along);
    return 0.5 + disk * (0.499 / max(0.499,length(disk)));
}

// The palette of a simulated guide moves rings independently. Recover
// the deformed root-to-tip derivative from world and UV, retaining the
// authored tangent when a triangle has no UV gradient.
fn strand_axis(world: vec3<f32>, uv: vec2<f32>, tangent: vec3<f32>) -> vec3<f32> {
    let dx = dpdx(uv);
    let dy = dpdy(uv);
    let det = dx.x*dy.y - dy.x*dx.y;
    let t = dpdx(world)*dy.y - dpdy(world)*dx.y;
    if abs(det)>1e-12 && dot(t,t)>1e-22 {
        return normalize(t)*select(-1.0,1.0,det>0.0);
    }
    return tangent*inverseSqrt(max(dot(tangent,tangent),1e-16));
}
