// A particle's w holds foam as its fraction, and how much company the
// particle has in fifteenths: loose drops are drawn small.
fn liquid_share(w: f32) -> vec2<f32> { return vec2<f32>(fract(w) / 0.98, floor(w) / 15.0); }
