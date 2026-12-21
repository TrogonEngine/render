// ltc_edge is the vector form factor of the arc from a to b, unit vectors:
// cross(a, b) times a rational fit of acos(x) / sin(acos(x)) / 2pi.
fn ltc_edge(a: vec3<f32>, b: vec3<f32>) -> vec3<f32> {
    let x = dot(a, b);
    let y = abs(x);
    let p = 0.8543985 + (0.4965155 + 0.0145206 * y) * y;
    let q = 3.4175940 + (4.1616724 + y) * y;
    var th = p / q;
    if (x <= 0.0) {
        th = 0.5 * inverseSqrt(max(1.0 - x * x, 1e-7)) - th;
    }
    return cross(a, b) * th;
}

// area_form_factor is the integral of the clamped cosine over the polygon
// of count corners (around the light's front, relative to the shaded
// point, in the frame of its normal and view) after minv; front says the
// point is in front of the light. A polygon across the horizon is clipped
// to it first.
fn area_form_factor(minv: mat3x3<f32>, corners: array<vec3<f32>, 8>, count: u32, front: bool) -> f32 {
    var p: array<vec3<f32>, 9>;
    var lo = 1e30;
    var hi = -1e30;
    for (var i = 0u; i < count; i = i + 1u) {
        p[i] = minv * corners[i];
        lo = min(lo, p[i].z);
        hi = max(hi, p[i].z);
    }
    if (hi <= 0.0) {
        return 0.0;
    }
    var n = count;
    if (lo < 0.0) {
        // Sutherland-Hodgman against z = 0.
        var c: array<vec3<f32>, 9>;
        n = 0u;
        for (var i = 0u; i < count; i = i + 1u) {
            let a = p[i];
            let b = p[(i + 1u) % count];
            if (a.z >= 0.0) {
                c[n] = a;
                n = n + 1u;
            }
            if ((a.z >= 0.0) != (b.z >= 0.0)) {
                c[n] = mix(a, b, a.z / (a.z - b.z));
                n = n + 1u;
            }
        }
        p = c;
    }
    var f = vec3<f32>(0.0);
    var a = normalize(p[0]);
    let first = a;
    for (var i = 1u; i <= n; i = i + 1u) {
        var b = first;
        if (i < n) {
            b = normalize(p[i]);
        }
        f = f + ltc_edge(a, b);
        a = b;
    }
    // Corners around the light's front turn the other way seen from it.
    return max(select(f.z, -f.z, front), 0.0);
}

// Both the camera and mirror need the same clipped polygon, in the
// local frame of the receiver. Discs use an equal-area octagon.
fn area_corners(to: vec3<f32>, right: vec3<f32>, up: vec3<f32>, kind: u32, n: vec3<f32>, v: vec3<f32>) -> array<vec3<f32>, 8> {
    var corners: array<vec3<f32>, 8>;
    var count = 4u;
    let c = -to;
    if (kind >= 4u) {
        // An octagon of the disc's area: its corners sqrt(pi / (2 sqrt 2))
        // of the radius out.
        count = 8u;
        for (var i = 0u; i < 8u; i = i + 1u) {
            let t = f32(i) * 0.7853982;
            corners[i] = c + (right * cos(t) + up * sin(t)) * 1.0539074;
        }
    } else {
        corners[0] = c - right - up;
        corners[1] = c + right - up;
        corners[2] = c + right + up;
        corners[3] = c - right + up;
    }
    // The frame of the normal and the view.
    let nv = dot(n, v);
    var t1 = v - n * nv;
    if (dot(t1, t1) < 1e-8) {
        t1 = select(vec3<f32>(1.0, 0.0, 0.0), vec3<f32>(0.0, 1.0, 0.0), abs(n.x) > 0.9) - n * select(n.x, n.y, abs(n.x) > 0.9);
    }
    t1 = normalize(t1);
    let frame_t = transpose(mat3x3<f32>(t1, cross(n, t1), n));
    for (var i = 0u; i < count; i = i + 1u) {
        corners[i] = frame_t * corners[i];
    }
    return corners;
}
