// The painterly look: an anisotropic Kuwahara filter.
//
// The structure tensor of the picture says which way its edges run. An ellipse
// along them is cut into eight sectors, and each pixel takes the mean of the
// sectors that vary least. So strokes follow shapes and edges stay sharp.
//
// Kyprianidis, Semmo, Kang, Doellner: Anisotropic Kuwahara Filtering with
// Polynomial Weighting Functions (2010).
#include "frame.wgsl"
#include "post_pass.wgsl"
#include "style_pass.wgsl"
#include "style_color.wgsl"
#include "fullscreen.wgsl"

@vertex
fn vs_main(@builtin(vertex_index) i: u32) -> @builtin(position) vec4<f32> {
    return fullscreen(i, 0.0);
}

// picture_at reads the picture at a pixel, as the eye sees its brightness.
fn picture_at(p: vec2<f32>) -> vec3<f32> {
    let size = 1.0 / style.size.xy;
    let q = clamp(p, vec2<f32>(0.5), size - 0.5) * style.size.zw;
    return sqrt(max(style_decode(textureSampleLevel(style_picture, post_sampler, q, 0.0).rgb), vec3<f32>(0.0)));
}

@fragment
fn fs_tensor(@builtin(position) pos: vec4<f32>) -> @location(0) vec4<f32> {
    let p = pos.xy * 2.0;
    let a = picture_at(p + vec2<f32>(-2.0, -2.0));
    let b = picture_at(p + vec2<f32>(0.0, -2.0));
    let c = picture_at(p + vec2<f32>(2.0, -2.0));
    let d = picture_at(p + vec2<f32>(-2.0, 0.0));
    let e = picture_at(p + vec2<f32>(2.0, 0.0));
    let f = picture_at(p + vec2<f32>(-2.0, 2.0));
    let g = picture_at(p + vec2<f32>(0.0, 2.0));
    let h = picture_at(p + vec2<f32>(2.0, 2.0));
    let x = (c + 2.0 * e + h - a - 2.0 * d - f) * 0.25;
    let y = (f + 2.0 * g + h - a - 2.0 * b - c) * 0.25;
    return vec4<f32>(dot(x, x), dot(x, y), dot(y, y), 1.0);
}

// A Gaussian of two texels, each tap between two of them.
fn smooth_flow(p: vec2<f32>, step: vec2<f32>) -> vec4<f32> {
    let size = 1.0 / style.flow_size.xy;
    var sum = textureSampleLevel(style_flow, post_sampler, p * style.flow_size.zw, 0.0) * 0.2042;
    for (var i = 0; i < 2; i = i + 1) {
        let at = select(1.4069, 3.2942, i == 1);
        let w = select(0.3040, 0.0939, i == 1);
        for (var s = -1.0; s < 2.0; s = s + 2.0) {
            let q = clamp(p + step * (at * s), vec2<f32>(0.5), size - 0.5);
            sum += textureSampleLevel(style_flow, post_sampler, q * style.flow_size.zw, 0.0) * w;
        }
    }
    return sum;
}

@fragment
fn fs_across(@builtin(position) pos: vec4<f32>) -> @location(0) vec4<f32> {
    return smooth_flow(pos.xy, vec2<f32>(1.0, 0.0));
}

@fragment
fn fs_down(@builtin(position) pos: vec4<f32>) -> @location(0) vec4<f32> {
    return smooth_flow(pos.xy, vec2<f32>(0.0, 1.0));
}

const TAPS = 40;

@fragment
fn fs_paint(@builtin(position) pos: vec4<f32>) -> @location(0) vec4<f32> {
    let half = 1.0 / style.flow_size.xy;
    let t = textureSampleLevel(style_flow, post_sampler, clamp(pos.xy * 0.5, vec2<f32>(0.5), half - 0.5) * style.flow_size.zw, 0.0).xyz;
    // The eigenvalues of the tensor are how much the picture changes across
    // and along the edge.
    let root = sqrt(max((t.x - t.z) * (t.x - t.z) + 4.0 * t.y * t.y, 0.0));
    let across = 0.5 * (t.x + t.z + root);
    var along = vec2<f32>(across - t.x, -t.y);
    if (dot(along, along) < 1e-12) { along = select(vec2<f32>(0.0, 1.0), vec2<f32>(1.0, 0.0), t.z > t.x); }
    along = normalize(along);
    // Noise in an even area has no direction.
    let uneven = root / (t.x + t.z + 1e-4);
    let stretch = 1.0 + uneven * style.paint.z;
    let major = along * (style.paint.y * stretch);
    let minor = vec2<f32>(-along.y, along.x) * (style.paint.y / stretch);

    // Polynomials that are close to Gaussian sectors: overlap at the middle,
    // and how far each reaches to its sides.
    let zeta = 0.33;
    let eta = (zeta + cos(0.5890486)) / (sin(0.5890486) * sin(0.5890486));
    // Four sectors to a vector, those along the axes and those between: the
    // sums of their weights, colours and squares.
    var wa = vec4<f32>(0.0);
    var ra = vec4<f32>(0.0);
    var ga = vec4<f32>(0.0);
    var ba = vec4<f32>(0.0);
    var sa = vec4<f32>(0.0);
    var wb = vec4<f32>(0.0);
    var rb = vec4<f32>(0.0);
    var gb = vec4<f32>(0.0);
    var bb = vec4<f32>(0.0);
    var sb = vec4<f32>(0.0);
    // Points of a sunflower fill the ellipse evenly with few taps.
    var turn = vec2<f32>(1.0, 0.0);
    for (var i = 0; i < TAPS; i = i + 1) {
        let r2 = (f32(i) + 0.5) / f32(TAPS);
        let v = turn * sqrt(r2);
        turn = vec2<f32>(turn.x * -0.7373689 - turn.y * 0.6754903, turn.x * 0.6754903 + turn.y * -0.7373689);
        let c = picture_at(pos.xy + major * v.x + minor * v.y);
        let u = 0.70710678 * vec2<f32>(v.x - v.y, v.x + v.y);
        var a = max(vec4<f32>(v.y, -v.x, -v.y, v.x) + (zeta - eta * v * v).xyxy, vec4<f32>(0.0));
        var b = max(vec4<f32>(u.y, -u.x, -u.y, u.x) + (zeta - eta * u * u).xyxy, vec4<f32>(0.0));
        a *= a;
        b *= b;
        let g = exp(-3.125 * r2) / max(dot(a + b, vec4<f32>(1.0)), 1e-6);
        a *= g;
        b *= g;
        let square = dot(c, c);
        wa += a;
        ra += a * c.r;
        ga += a * c.g;
        ba += a * c.b;
        sa += a * square;
        wb += b;
        rb += b * c.r;
        gb += b * c.g;
        bb += b * c.b;
        sb += b * square;
    }
    wa = 1.0 / max(wa, vec4<f32>(1e-6));
    wb = 1.0 / max(wb, vec4<f32>(1e-6));
    ra *= wa;
    ga *= wa;
    ba *= wa;
    rb *= wb;
    gb *= wb;
    bb *= wb;
    // An even sector counts, an uneven one has an edge in it.
    var ka = 500.0 * abs(sa * wa - ra * ra - ga * ga - ba * ba);
    var kb = 500.0 * abs(sb * wb - rb * rb - gb * gb - bb * bb);
    ka *= ka;
    kb *= kb;
    ka = 1.0 / (1.0 + ka * ka);
    kb = 1.0 / (1.0 + kb * kb);
    let painted = vec3<f32>(dot(ra, ka) + dot(rb, kb), dot(ga, ka) + dot(gb, kb), dot(ba, ka) + dot(bb, kb)) / dot(ka + kb, vec4<f32>(1.0));
    let c = mix(picture_at(pos.xy), painted, style.paint.x);
    return style_encode(c * c);
}
