// Word offsets within a material header match rayCoverage.pack. A missing
// second UV set falls back to the first, just as in the raster vertex shader.
fn surface_uv(h: Hit, header: u32, mask: u32) -> vec2<f32> {
    let extra = rt_coverage[header + 5u];
    let second = extra != 0u && (rt_coverage[header + 6u] & mask) != 0u;
    let coords = select(rt_coverage[header + 1u], extra, second);
    if (coords == 0u) { return vec2<f32>(0.0); }
    let stride = select(2u, 6u, second);
    let k = coords + (h.tri - rt_instances[h.inst].offsets.y) * 3u * stride;
    return corner_uv(k) * (1.0 - h.uv.x - h.uv.y) + corner_uv(k + stride) * h.uv.x + corner_uv(k + 2u * stride) * h.uv.y;
}

fn ray_corner_color(i: u32) -> vec4<f32> {
    return vec4<f32>(corner_uv(i), corner_uv(i+2u));
}

fn surface_color(h: Hit) -> vec4<f32> {
    let offsets = rt_instances[h.inst].offsets;
    if (offsets.w == 0u) { return vec4<f32>(1.0); }
    let extra = rt_coverage[offsets.w + 5u];
    if (extra == 0u) { return vec4<f32>(1.0); }
    let i = extra + (h.tri - offsets.y) * 18u + 2u;
    return ray_corner_color(i) * (1.0 - h.uv.x - h.uv.y) + ray_corner_color(i+6u) * h.uv.x + ray_corner_color(i+12u) * h.uv.y;
}

fn ray_texel(base: u32, p: vec2<i32>) -> vec3<f32> {
    let xy = vec2<u32>(p + vec2<i32>(128)) & vec2<u32>(127u);
    let encoded = unpack4x8unorm(rt_coverage[base + xy.y*128u + xy.x]).rgb;
    return encoded * encoded;
}

fn ray_map(h: Hit, field: u32, mask: u32) -> vec3<f32> {
    let header = rt_instances[h.inst].offsets.w;
    if (header == 0u) { return vec3<f32>(1.0); }
    let start = rt_coverage[header+field];
    if (start == 0u) { return vec3<f32>(1.0); }
    let uv = surface_uv(h, header, mask);
    var st = fract(uv) * 128.0 - vec2<f32>(0.5);
    if (field == 7u && (rt_coverage[header+6u] & 0x80000000u) != 0u) {
        st = clamp(uv * 128.0 - vec2<f32>(0.5), vec2<f32>(0.0), vec2<f32>(127.0));
    }
    let p = vec2<i32>(floor(st));
    let f = fract(st);
    return mix(mix(ray_texel(start,p),ray_texel(start,p+vec2<i32>(1,0)),f.x),
               mix(ray_texel(start,p+vec2<i32>(0,1)),ray_texel(start,p+vec2<i32>(1,1)),f.x),f.y);
}
