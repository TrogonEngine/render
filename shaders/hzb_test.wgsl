// The sphere is outside one of the frustum's planes (reverse Z: the near
// plane is z = w, the far one at infinity).
fn outside(c: vec3<f32>, r: f32) -> bool {
    let m = frame.view_proj;
    let row0 = vec4<f32>(m[0].x, m[1].x, m[2].x, m[3].x);
    let row1 = vec4<f32>(m[0].y, m[1].y, m[2].y, m[3].y);
    let row2 = vec4<f32>(m[0].z, m[1].z, m[2].z, m[3].z);
    let row3 = vec4<f32>(m[0].w, m[1].w, m[2].w, m[3].w);
    let planes = array<vec4<f32>, 5>(row3 + row0, row3 - row0, row3 + row1, row3 - row1, row3 - row2);
    for (var i = 0; i < 5; i = i + 1) {
        let p = planes[i];
        if (dot(p.xyz, c) + p.w < -r * length(p.xyz)) {
            return true;
        }
    }
    return false;
}

// occluded is true when the sphere is behind the depth pyramid: the
// nearest corner of its box is farther than the farthest depth in the
// pyramid texels that cover the box on screen.
fn occluded(c: vec3<f32>, r: f32) -> bool {
    var lo = vec2<f32>(3e38);
    var hi = vec2<f32>(-3e38);
    var near = 0.0;
    for (var i = 0u; i < 8u; i = i + 1u) {
        let o = vec3<f32>(f32(i & 1u), f32((i >> 1u) & 1u), f32((i >> 2u) & 1u)) * 2.0 - 1.0;
        let q = frame.view_proj * vec4<f32>(c + o * r, 1.0);
        if (q.w <= 1e-5) {
            return false; // crosses the camera plane
        }
        let ndc = q.xyz / q.w;
        lo = min(lo, ndc.xy);
        hi = max(hi, ndc.xy);
        near = max(near, ndc.z);
    }
    let size = occ_info.size.xy;
    // Pixels: x right, y down.
    let p0 = clamp(vec2<f32>(lo.x * 0.5 + 0.5, 0.5 - hi.y * 0.5) * size, vec2<f32>(0.0), size - 1.0);
    let p1 = clamp(vec2<f32>(hi.x * 0.5 + 0.5, 0.5 - lo.y * 0.5) * size, vec2<f32>(0.0), size - 1.0);
    let a = vec2<u32>(p0);
    let b = vec2<u32>(p1);
    // The finest level where the box spans at most 2x2 texels.
    let last = occ_info.params.x - 1u;
    var l = 0u;
    loop {
        let s = l + 1u;
        if (l >= last || ((b.x >> s) - (a.x >> s) <= 1u && (b.y >> s) - (a.y >> s) <= 1u)) {
            break;
        }
        l = l + 1u;
    }
    let s = l + 1u;
    let lv = occ_info.levels[l];
    let t0 = min(a >> vec2<u32>(s), lv.yz - 1u);
    let t1 = min(b >> vec2<u32>(s), lv.yz - 1u);
    var far = 1.0;
    for (var y = t0.y; y <= t1.y; y = y + 1u) {
        for (var x = t0.x; x <= t1.x; x = x + 1u) {
            far = min(far, occ_hzb[lv.x + y * lv.y + x]);
        }
    }
    return near < far;
}
