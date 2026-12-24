// Directional FXAA on display-linear colour. Work in scene texels, including
// when the output is upscaled. Every tap clamps inside the active viewport
// so an oversized allocation cannot contribute stale pixels at the edges.
fn fxaa_sample(p: vec2<f32>, glow: vec3<f32>, fog: vec4<f32>) -> vec3<f32> {
    let sample_rgb = textureSampleLevel(hdr, post_sampler, target_uv(p), 0.0).rgb;
    return tone_map((mix(sample_rgb, glow, frame.post.x)*fog.w + fog.rgb) * gain(p * frame.viewport.zw));
}

fn fxaa_luma(rgb: vec3<f32>) -> f32 {
    return sqrt(dot(rgb, vec3<f32>(0.2126, 0.7152, 0.0722)));
}

fn fxaa(p: vec2<f32>, center: vec3<f32>, glow: vec3<f32>, fog: vec4<f32>) -> vec3<f32> {
    let nw = fxaa_luma(fxaa_sample(p + vec2<f32>(-1.0, -1.0), glow, fog));
    let ne = fxaa_luma(fxaa_sample(p + vec2<f32>( 1.0, -1.0), glow, fog));
    let sw = fxaa_luma(fxaa_sample(p + vec2<f32>(-1.0,  1.0), glow, fog));
    let se = fxaa_luma(fxaa_sample(p + vec2<f32>( 1.0,  1.0), glow, fog));
    let mid = fxaa_luma(center);
    let lo = min(mid, min(min(nw, ne), min(sw, se)));
    let hi = max(mid, max(max(nw, ne), max(sw, se)));
    if (hi - lo < max(0.03125, hi * 0.125)) {
        return center;
    }

    // Follow the local edge. Bound the span to avoid mixing distant edges.
    let tangent = vec2<f32>((sw + se) - (nw + ne), (nw + sw) - (ne + se));
    let bias = max((nw + ne + sw + se) * 0.03125, 0.0078125);
    let step_uv = clamp(tangent / (min(abs(tangent.x), abs(tangent.y)) + bias),
                        vec2<f32>(-8.0), vec2<f32>(8.0));
    let inner = 0.5 * (fxaa_sample(p - step_uv / 6.0, glow, fog) + fxaa_sample(p + step_uv / 6.0, glow, fog));
    let wide = 0.5 * inner + 0.25 * (fxaa_sample(p - step_uv * 0.5, glow, fog) + fxaa_sample(p + step_uv * 0.5, glow, fog));
    let luma = fxaa_luma(wide);
    return select(wide, inner, luma < lo || luma > hi);
}
