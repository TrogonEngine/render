// The working memory of caustics (caustics.go). Includers define
// caustic_word, which reads it.
//
//	0-3    size of this picture and of the last one
//	4      frame, 5 whether there is history, 6 which half holds the last one
//	7      photons, 8 pairs of a light and a caster, 9 words before the pixels
//	10     allocated width, 11 frames to keep, 12 splat scale, 13 strength
//	14     1: split white light, 15 pixels of one half
//	16-31  last clip space, by rows, 32-35 the row of its view distance
//	36     pairs, 8 words each
//
// Photons follow the pairs, 8 words each: position, light, normal, radius.
// Then two halves of history, 3 words a pixel: light, frames, distance.
const CAUSTIC_PAIRS: u32 = 36u;
const CAUSTIC_PHOTONS: u32 = 1024u;

fn caustic_float(i: u32) -> f32 { return bitcast<f32>(caustic_word(i)); }
fn caustic_row(i: u32) -> vec4<f32> {
    return vec4<f32>(caustic_float(i), caustic_float(i + 1u), caustic_float(i + 2u), caustic_float(i + 3u));
}
fn caustic_size() -> vec2<i32> { return vec2<i32>(i32(caustic_word(0u)), i32(caustic_word(1u))); }
fn caustic_old_size() -> vec2<i32> { return vec2<i32>(i32(caustic_word(2u)), i32(caustic_word(3u))); }

fn caustic_at(px: vec2<i32>, old: bool) -> u32 {
    let half = select(1u - caustic_word(6u), caustic_word(6u), old);
    return caustic_word(9u) + 3u * (half * caustic_word(15u) + u32(px.y) * caustic_word(10u) + u32(px.x));
}

fn caustic_encode_normal(n: vec3<f32>) -> u32 {
    let v = n / (abs(n.x) + abs(n.y) + abs(n.z));
    let folded = (1.0 - abs(v.yx)) * select(vec2<f32>(-1.0), vec2<f32>(1.0), v.xy >= vec2<f32>(0.0));
    return pack2x16snorm(select(v.xy, folded, v.z < 0.0));
}

fn caustic_normal(w: u32) -> vec3<f32> {
    let e = unpack2x16snorm(w);
    var n = vec3<f32>(e, 1.0 - abs(e.x) - abs(e.y));
    if (n.z < 0.0) {
        n = vec3<f32>((1.0 - abs(n.yx)) * select(vec2<f32>(-1.0), vec2<f32>(1.0), n.xy >= vec2<f32>(0.0)), n.z);
    }
    return normalize(n);
}
