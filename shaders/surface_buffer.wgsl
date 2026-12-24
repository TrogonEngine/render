// The material a pixel shows, in one RGBA16Float texel: half floats are the
// widest colour format every backend renders to. Each channel carries 15
// bits as a sign, four exponent bits and the mantissa, so it is always a
// normal number, which no driver rounds, flushes or turns into a NaN. A
// cleared texel (exponent 0) means that no traced material covers the pixel.
struct SurfaceTexel {
    albedo: vec3<f32>,
    normal: vec3<f32>,
    rough: f32,
    metal: f32,
    valid: bool,
};

fn surface_half(c: u32) -> f32 {
    return unpack2x16float(((c & 0x4000u) << 1u) | ((((c >> 10u) & 15u) + 8u) << 10u) | (c & 1023u)).x;
}

fn surface_code(v: f32) -> u32 {
    let h = pack2x16float(vec2<f32>(v, 0.0));
    return ((h >> 1u) & 0x4000u) | ((((h >> 10u) & 31u) - 8u) << 10u) | (h & 1023u);
}

fn surface_pack(albedo: vec3<f32>, normal: vec3<f32>, rough: f32, metal: f32) -> vec4<f32> {
    let c = vec3<u32>(sqrt(clamp(albedo, vec3<f32>(0.0), vec3<f32>(1.0))) * 255.0 + 0.5);
    let v = normal / (abs(normal.x) + abs(normal.y) + abs(normal.z));
    let folded = (1.0 - abs(v.yx)) * select(vec2<f32>(-1.0), vec2<f32>(1.0), v.xy >= vec2<f32>(0.0));
    let e = vec2<u32>(clamp(select(v.xy, folded, v.z < 0.0) * 0.5 + 0.5, vec2<f32>(0.0), vec2<f32>(1.0)) * 2046.0 + 0.5);
    let r = u32(clamp(rough, 0.0, 1.0) * 127.0 + 0.5);
    let m = u32(clamp(metal, 0.0, 1.0) * 63.0 + 0.5);
    return vec4<f32>(surface_half(c.x | ((c.y & 127u) << 8u)), surface_half((c.y >> 7u) | (c.z << 1u) | (m << 9u)),
        surface_half(e.x | ((r & 15u) << 11u)), surface_half(e.y | ((r >> 4u) << 11u)));
}

fn surface_unpack(t: vec4<f32>) -> SurfaceTexel {
    if (t.x == 0.0) { return SurfaceTexel(vec3<f32>(0.0), vec3<f32>(0.0, 0.0, 1.0), 1.0, 0.0, false); }
    let a = surface_code(t.x);
    let b = surface_code(t.y);
    let c = surface_code(t.z);
    let d = surface_code(t.w);
    let q = vec3<f32>(f32(a & 255u), f32((a >> 8u) | ((b & 1u) << 7u)), f32((b >> 1u) & 255u)) / 255.0;
    let e = vec2<f32>(f32(c & 2047u), f32(d & 2047u)) / 1023.0 - 1.0;
    var n = vec3<f32>(e, 1.0 - abs(e.x) - abs(e.y));
    if (n.z < 0.0) {
        n = vec3<f32>((1.0 - abs(n.yx)) * select(vec2<f32>(-1.0), vec2<f32>(1.0), n.xy >= vec2<f32>(0.0)), n.z);
    }
    return SurfaceTexel(q * q, normalize(n), f32((c >> 11u) | ((d >> 11u) << 4u)) / 127.0, f32(b >> 9u) / 63.0, true);
}
