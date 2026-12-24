#include "srgb.wgsl"
#include "pq.wgsl"

// overlay_color encodes a linear Rec.709 colour for a pass that draws onto
// the finished output. It is not exposed or tone mapped. An HDR output
// shows white at the configured UI luminance. LINEAR_OUT marks outputs
// that hold linear values or encode sRGB themselves.
fn overlay_color(c: vec3<f32>) -> vec3<f32> {
    let m = c * select(1.0, frame.display.z, frame.display.y > 0.0);
    if (frame.display.w > 0.0) { return hdr10_pq(m); }
#ifdef LINEAR_OUT
    return m;
#else
    return srgb(m);
#endif
}
