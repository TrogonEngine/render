// A rectangle or disc whose face is a picture: linearly transformed cosines
// with a texture (Heitz et al., "Real-Time Polygonal-Light Shading with
// Linearly Transformed Cosines", SIGGRAPH 2016). The amount of light is the
// plain light's. Its colour is the picture where the mean direction of what
// is in view meets the light, blurred by the size of the lobe there.

// area_vector is area_form_factor before its projection on the normal.
fn area_vector(minv: mat3x3<f32>, shape: AreaShape) -> vec3<f32> {
    let count = select(4u, 8u, shape.disc);
    var first = vec3<f32>(0.0);
    var prev = first;
    var started = false;
    var visible = false;
    var sum = vec3<f32>(0.0);
    let origin = minv * area_corner(shape, 0u);
    var a = origin;
    for (var i = 1u; i <= count; i = i + 1u) {
        var b = origin;
        if (i < count) { b = minv * area_corner(shape, i); }
        visible = visible || a.z > 0.0;
        if (a.z >= 0.0) {
            let unit = normalize(a);
            if (started) { sum += cross(prev, unit) * ltc_angle(dot(prev, unit)); }
            else { first = unit; started = true; }
            prev = unit;
        }
        if ((a.z >= 0.0) != (b.z >= 0.0)) {
            let hit = normalize(mix(a, b, a.z / (a.z - b.z)));
            if (started) { sum += cross(prev, hit) * ltc_angle(dot(prev, hit)); }
            else { first = hit; started = true; }
            prev = hit;
        }
        a = b;
    }
    if (!visible) { return vec3<f32>(0.0); }
    return sum + cross(prev, first) * ltc_angle(dot(prev, first));
}

// area_picture is the light of a lobe, which minv turns into a cosine, from
// the picture index on the shape.
fn area_picture(minv: mat3x3<f32>, shape: AreaShape, front: bool, index: u32) -> vec3<f32> {
    let sum = area_vector(minv, shape);
    let toward = select(sum, -sum, front);
    if (toward.z <= 0.0) {
        return vec3<f32>(0.0);
    }
    let center = minv * (shape.local * shape.center);
    let right = minv * (shape.local * shape.right);
    let up = minv * (shape.local * shape.up);
    let normal = cross(right, up);
    let area = max(length(normal), 1e-9);
    let dir = normalize(toward);
    let height = dot(normal, center);
    let along = dot(normal, dir);
    // The mean direction meets the light, but for rounding at its edge.
    let reach = clamp(height / select(min(along, -1e-6), max(along, 1e-6), along > 0.0), 0.0, 1e5);
    let at = dir * reach - center;
    let rr = dot(right, right);
    let ru = dot(right, up);
    let uu = dot(up, up);
    let inv = 1.0 / max(rr * uu - ru * ru, 1e-12);
    let st = clamp(vec2<f32>(dot(at, right) * uu - dot(at, up) * ru, dot(at, up) * rr - dot(at, right) * ru) * inv, vec2<f32>(-1.0), vec2<f32>(1.0));
    // 0.36 of the geometric mean of the distances to the light's plane and
    // along the lobe: least squares against integrating 150 set-ups.
    let blur = 0.36 * sqrt(abs(height) / area * reach) / (2.0 * sqrt(area));
    return toward.z * light_image(index, vec2<f32>(0.5 + 0.5 * st.x, 0.5 - 0.5 * st.y), blur, false);
}
