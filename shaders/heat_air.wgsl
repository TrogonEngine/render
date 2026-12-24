// How hot air bends light, for volumes and particles.
#include "weather_noise.wgsl"

// The tangent of the angle that a metre of air of strength 1 bends by, at most.
const HEAT_BEND: f32 = 0.03;

fn heat_octave(p: vec3<f32>) -> vec2<f32> {
    // The gradient of the air's density is what bends; two fields that have
    // nothing to do with each other look the same.
    return vec2<f32>(fog_noise3(p), fog_noise3(p.zxy + vec3<f32>(31.7, 11.3, 5.9))) - 0.5;
}

// heat_ripple is the direction the air bends light at a point, about -0.5 to
// 0.5. Ripples smaller than a few pixels, footprint metres each, would only
// flicker, so wider ones take their place.
fn heat_ripple(world: vec3<f32>, moved: vec3<f32>, size: f32, footprint: f32) -> vec2<f32> {
    let level = max(log2(9.0 * footprint / size), 0.0);
    let low = floor(level);
    let a = size * exp2(low);
    // Two layers that rise at different speeds change shape together.
    let p = (world - moved) / a;
    let q = (world - moved * 0.6) / a;
    let near = heat_octave(p) * 0.65 + heat_octave(q * 1.9 + 17.0) * 0.35;
    if (level <= 0.0) { return near; }
    let far = heat_octave(p * 0.5) * 0.65 + heat_octave(q * 0.95 + 17.0) * 0.35;
    return mix(near, far, level - low);
}

// heat_shift is how far the light from very far away moves on the picture, in
// heights of it, when air bends it by a tangent of bend. From nearer by it
// moves less (hot_uv.wgsl). That takes each pixel's own depth, which this
// smaller texture does not have.
fn heat_shift(bend: vec2<f32>) -> vec2<f32> {
    return bend * (0.5 * abs(frame.proj[1][1]));
}
