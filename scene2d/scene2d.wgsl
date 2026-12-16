// 2D overlay quads (trogon.scene2d): one instance per quad, a clip-space
// rectangle (left, top, right, bottom), an sRGB colour, the rectangle in
// pixels and its relief. Feature key: LINEAR_OUT decodes the colour for
// outputs that encode sRGB themselves. light2d.wgsl comes before this file.

struct QuadOut {
    @builtin(position) clip: vec4<f32>,
    @location(0) color: vec4<f32>,
    @location(1) @interpolate(flat) pixels: vec4<f32>,
    @location(2) @interpolate(flat) relief: vec4<f32>, // light, bevel, height, shine
};

@vertex
fn vs_main(@builtin(vertex_index) i: u32, @location(0) rect: vec4<f32>,
           @location(1) color: vec4<f32>, @location(2) pixels: vec4<f32>,
           @location(3) relief: vec4<f32>) -> QuadOut {
    var p = rect.xy;
    if (i == 1u || i == 4u || i == 5u) { p.x = rect.z; }
    if (i == 2u || i == 3u || i == 5u) { p.y = rect.w; }
    var out: QuadOut;
    out.clip = vec4<f32>(p, 0.0, 1.0);
    out.color = color;
    out.pixels = pixels;
    out.relief = relief;
    return out;
}

@fragment
fn fs_main(in: QuadOut) -> @location(0) vec4<f32> {
    if (in.relief.x > 0.0) {
        let p = in.clip.xy;
        // The normal leans out over the bevel, more towards the edge.
        let bevel = max(in.relief.y, 1e-3);
        let a = clamp(vec2<f32>(1.0) - (p - in.pixels.xy) / bevel, vec2<f32>(0.0), vec2<f32>(1.0));
        let b = clamp(vec2<f32>(1.0) - (in.pixels.zw - p) / bevel, vec2<f32>(0.0), vec2<f32>(1.0));
        let n = normalize(vec3<f32>(b - a, 1.0));
        // A bevel is the sprite's side: start outside its own shadow.
        let out = select(vec2<f32>(0.0), (vec2<f32>(1.0) - b) * bevel + vec2<f32>(0.5), b > vec2<f32>(0.0))
            - select(vec2<f32>(0.0), (vec2<f32>(1.0) - a) * bevel + vec2<f32>(0.5), a > vec2<f32>(0.0));
        let light = l2_lit(vec3<f32>(p + out, in.relief.z), n, 0.0, in.relief.w);
        let base = l2_linear(in.color.rgb);
        return vec4<f32>(l2_shown(base * mix(vec3<f32>(1.0), light.rgb, in.relief.x) + vec3<f32>(light.w)), in.color.a);
    }
#ifdef LINEAR_OUT
    return vec4<f32>(l2_linear(in.color.rgb), in.color.a);
#else
    return in.color;
#endif
}
