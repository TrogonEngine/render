// For x the cosine of an angle, approximates acos(x) / sin(acos(x)) / 2pi.
fn ltc_angle(x: f32) -> f32 {
    let y = abs(x);
    let p = 0.8543985 + (0.4965155 + 0.0145206 * y) * y;
    let q = 3.4175940 + (4.1616724 + y) * y;
    var th = p / q;
    if (x <= 0.0) {
        th = 0.5 * inverseSqrt(max(1.0 - x * x, 1e-7)) - th;
    }
    return th;
}

// Only the Z component of the arc's form factor contributes to the integral.
fn ltc_edge(a: vec3<f32>, b: vec3<f32>) -> f32 {
    return (a.x * b.y - a.y * b.x) * ltc_angle(dot(a, b));
}

// The camera and reflected hits share the receiver frame. Generate corners
// as we need them so each pixel keeps no arrays of polygon vertices.
struct AreaShape {
    center: vec3<f32>,
    right: vec3<f32>,
    up: vec3<f32>,
    local: mat3x3<f32>,
    disc: bool,
}

fn area_shape(to: vec3<f32>, right: vec3<f32>, up: vec3<f32>, kind: u32, n: vec3<f32>, v: vec3<f32>) -> AreaShape {
    // The frame of the normal and the view.
    let nv = dot(n, v);
    var t1 = v - n * nv;
    if (dot(t1, t1) < 1e-8) {
        t1 = select(vec3<f32>(1.0, 0.0, 0.0), vec3<f32>(0.0, 1.0, 0.0), abs(n.x) > 0.9) - n * select(n.x, n.y, abs(n.x) > 0.9);
    }
    t1 = normalize(t1);
    let frame_t = transpose(mat3x3<f32>(t1, cross(n, t1), n));
    return AreaShape(-to, right, up, frame_t, kind >= 4u);
}

fn area_corner(s: AreaShape, i: u32) -> vec3<f32> {
    if (s.disc) {
        // Equal-area octagon with radius sqrt(pi / (2 sqrt 2)).
        let t = f32(i) * 0.7853982;
        return s.local * (s.center + (s.right * cos(t) + s.up * sin(t)) * 1.0539074);
    }
    let right = select(-s.right, s.right, i == 1u || i == 2u);
    let up = select(-s.up, s.up, i >= 2u);
    return s.local * (s.center + right + up);
}

// Integrate the clamped cosine over the light after applying minv. Clip
// at the transformed horizon. The winding reverses on the light's front.
fn area_form_factor(minv: mat3x3<f32>, shape: AreaShape, front: bool) -> f32 {
    let count = select(4u, 8u, shape.disc);
    // Rectangles entirely above the horizon need neither clipping nor
    // dynamic indexing. Keep the four edges in their original order.
    if (count == 4u) {
        let a = minv * area_corner(shape, 0u);
        let b = minv * area_corner(shape, 1u);
        let c = minv * area_corner(shape, 2u);
        let d = minv * area_corner(shape, 3u);
        let z = vec4<f32>(a.z, b.z, c.z, d.z);
        if (all(z <= vec4<f32>(0.0))) { return 0.0; }
        if (all(z >= vec4<f32>(0.0))) {
            let na = normalize(a);
            let nb = normalize(b);
            let nc = normalize(c);
            let nd = normalize(d);
            let f = ltc_edge(na, nb) + ltc_edge(nb, nc) + ltc_edge(nc, nd) + ltc_edge(nd, na);
            return max(select(f, -f, front), 0.0);
        }
    }

    // Stream the clipped polygon into the integral. The two horizon
    // intersections become adjacent even when several corners are hidden.
    var first = vec3<f32>(0.0);
    var prev = first;
    var started = false;
    var visible = false;
    var sum = 0.0;
    let origin = minv * area_corner(shape, 0u);
    var a = origin;
    for (var i = 1u; i <= count; i = i + 1u) {
        var b = origin;
        if (i < count) { b = minv * area_corner(shape, i); }
        visible = visible || a.z > 0.0;
        if (a.z >= 0.0) {
            let unit = normalize(a);
            if (started) { sum += ltc_edge(prev, unit); }
            else { first = unit; started = true; }
            prev = unit;
        }
        if ((a.z >= 0.0) != (b.z >= 0.0)) {
            let hit = normalize(mix(a, b, a.z / (a.z - b.z)));
            if (started) { sum += ltc_edge(prev, hit); }
            else { first = hit; started = true; }
            prev = hit;
        }
        a = b;
    }
    if (!visible) { return 0.0; }
    sum += ltc_edge(prev, first);
    return max(select(sum, -sum, front), 0.0);
}
