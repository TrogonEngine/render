// Include after mesh.wgsl. The four-sample path shades each fragment
// once. Hardware intersects the output mask with the triangle coverage.
#ifdef TROGON_SAMPLE_COVERAGE
struct CoveredColor {
    @location(0) color: vec4<f32>,
    @builtin(sample_mask) samples: u32,
};

fn covered_color(rgb: vec3<f32>, mask: u32) -> CoveredColor {
    return CoveredColor(vec4<f32>(rgb, 1.0), mask);
}

// Resolve exact quarters without dithering. For intermediate weights
// distribute only the fractional sample, with stable screen-space ranks.
fn coverage_bits(pos: vec2<f32>, weight: f32) -> u32 {
    let count = u32(clamp(weight * 4.0 + cell_rank(pos), 0.0, 4.0));
    // Standard 4x locations form opposite pairs (0,3) and (1,2).
    // Vary the starting corner but keep each successive mask nested.
    let first = (u32(pos.x) + 2u * u32(pos.y)) & 3u;
    let pair = (1u << first) | (1u << (first ^ 3u));
    let low = select(0u, 1u << first, count == 1u);
    let high = select(pair | (1u << (first ^ 1u)), 15u, count == 4u);
    return select(low, select(pair, high, count > 2u), count >= 2u);
}

fn cell_coverage(pos: vec2<f32>, fade: f32) -> u32 {
    if fade == 0.0 { return 15u; }
    let incoming = coverage_bits(pos, abs(fade));
    return select(15u ^ incoming, incoming, fade < 0.0);
}

// Approximate alpha at the standard four sample positions using the
// local gradient. Opposite samples have opposite offsets. No extra taps
// or per-sample shading, and flat texels retain the exact alpha test.
fn cutout_coverage(alpha: f32, cutoff: f32) -> u32 {
    let dx = dpdx(alpha);
    let dy = dpdy(alpha);
    let a = (dx + 3.0 * dy) * 0.125;
    let b = (3.0 * dx - dy) * 0.125;
    // Avoid extrapolating colour from transparent atlas padding.
    if alpha <= 0.0 || alpha >= 1.0 || cutoff <= 0.0 {
        return select(0u, 15u, alpha >= cutoff);
    }
    let d = alpha - cutoff;
    return select(0u, 1u, d >= a) | select(0u, 2u, d >= -b)
         | select(0u, 4u, d >= b) | select(0u, 8u, d >= -a);
}
#else
fn covered_color(rgb: vec3<f32>, mask: u32) -> vec4<f32> {
    return vec4<f32>(rgb, 1.0);
}

fn cell_coverage(pos: vec2<f32>, fade: f32) -> u32 {
    return select(1u, 0u, cell_hidden(pos,fade));
}

fn cutout_coverage(alpha: f32, cutoff: f32) -> u32 {
    return select(1u, 0u, alpha < cutoff);
}
#endif

#ifdef TROGON_SAMPLE_COVERAGE
fn material_color(rgb: vec3<f32>, opacity: f32, mask: u32) -> CoveredColor {
    return CoveredColor(vec4<f32>(rgb, opacity), mask);
}
#else
fn material_color(rgb: vec3<f32>, opacity: f32, mask: u32) -> vec4<f32> {
    return vec4<f32>(rgb, opacity);
}
#endif
