// 2D overlay quads (trogon.scene2d): one instance per quad, a clip-space
// rectangle (left, top, right, bottom) and an sRGB colour. Feature key:
// LINEAR_OUT decodes the colour for outputs that encode sRGB themselves.

struct QuadOut {
    @builtin(position) clip: vec4<f32>,
    @location(0) color: vec4<f32>,
};

@vertex
fn vs_main(@builtin(vertex_index) i: u32, @location(0) rect: vec4<f32>,
           @location(1) color: vec4<f32>) -> QuadOut {
    var p = rect.xy;
    if (i == 1u || i == 4u || i == 5u) { p.x = rect.z; }
    if (i == 2u || i == 3u || i == 5u) { p.y = rect.w; }
    var out: QuadOut;
    out.clip = vec4<f32>(p, 0.0, 1.0);
    out.color = color;
    return out;
}

fn linear(c: vec3<f32>) -> vec3<f32> {
    let lo = c / 12.92;
    let hi = pow((c + vec3<f32>(0.055)) / 1.055, vec3<f32>(2.4));
    return select(hi, lo, c <= vec3<f32>(0.04045));
}

@fragment
fn fs_main(in: QuadOut) -> @location(0) vec4<f32> {
#ifdef LINEAR_OUT
    return vec4<f32>(linear(in.color.rgb), in.color.a);
#else
    return in.color;
#endif
}
