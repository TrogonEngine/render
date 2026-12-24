// A tube light is a capsule of even radiance. Seen from a point it is a
// strip along its axis that faces the point, plus, as the view turns end
// on, the disc of its nearer end. Both are polygons, so the area lights'
// integrals (area_geometry.wgsl) shade it, near or far.
struct TubeFacing {
    right: vec3<f32>, // the strip's half sides
    up: vec3<f32>,
    past: f32,        // squared distance from the axis of the capsule
    end: vec3<f32>,   // from the nearer end's centre to the point
    end_radius: f32,  // 0 when the strip alone shows all of it
};

// to is the point as seen from the tube's centre, half_axis runs to its tip.
fn tube_facing(to: vec3<f32>, half_axis: vec3<f32>, radius: f32) -> TubeFacing {
    let half_length = length(half_axis);
    let axis = half_axis / half_length;
    let straight = max(half_length - radius, 0.0);
    let along = dot(to, axis);
    var q = to - axis * along;
    if (dot(q, q) < 1e-10) {
        q = cross(axis, select(vec3<f32>(1.0, 0.0, 0.0), vec3<f32>(0.0, 1.0, 0.0), abs(axis.x) > 0.9)) * 1e-5;
    }
    let d = length(q);
    let end = to - axis * clamp(along, -straight, straight);
    let past = max(dot(end, end), 1e-10);
    // Up close the outline of a cylinder is wider than its radius.
    let wide = radius / sqrt(max(1.0 - radius * radius / (d * d), 0.25));
    // The ends add pi r^2 to the outline: as much as pi/4 r at each tip.
    let right = axis * (straight + 0.7853982 * radius);
    let up = cross(q / d, axis) * wide;
    let share = 1.0 - d / sqrt(past);
    return TubeFacing(right, up, past, end, select(0.0, radius * sqrt(share), share > 0.02));
}

fn tube_end(t: TubeFacing, n: vec3<f32>, v: vec3<f32>) -> AreaShape {
    let front = normalize(t.end);
    let side = normalize(cross(front, select(vec3<f32>(1.0, 0.0, 0.0), vec3<f32>(0.0, 1.0, 0.0), abs(front.x) > 0.9)));
    return area_shape(t.end, side * t.end_radius, cross(front, side) * t.end_radius, 4u, n, v);
}

// encodeLight marks a tube with a quarter in its type, over the two-sided
// rectangle that shaders without tube lights take it for.
fn is_tube(kind: f32) -> bool {
    return kind > 3.1 && fract(kind) >= 0.25;
}
