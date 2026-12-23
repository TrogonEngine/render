// The opaque RGBA16F target has one spare component. Use negative normal
// half floats for a 12-bit RGB distance profile and a two-bit diffuse share.
// The low 13 mantissa bits of the corresponding f32 must be zero so the
// tag survives an unfiltered half-float store and load without rounding.
const SKIN_BASE: u32 = 0x39800000u; // 2^-12. The largest tag is below 16.

fn skin_luma(rgb: vec3<f32>) -> f32 {
    return dot(rgb, vec3<f32>(0.2126,0.7152,0.0722));
}

fn skin_tag(distance: vec3<f32>, body: f32, radiance: vec3<f32>) -> f32 {
    // Half-octaves around 1 mm. Zero disables just that channel.
    let step = round(log2(max(distance * 1000.0, vec3<f32>(1e-6))) * 2.0 + 8.0);
    let rgb = vec3<u32>(select(vec3<f32>(0.0), clamp(step,vec3<f32>(1.0),vec3<f32>(15.0)), distance > vec3<f32>(0.0)));
    // An unlit part of the same surface can still receive scattered light.
    let total = skin_luma(radiance);
    let share = select(clamp(body / max(total,1e-6),0.0,1.0), 1.0, total < 1e-6);
    let code = rgb.x | (rgb.y << 4u) | (rgb.z << 8u) | (u32(round(share*3.0)) << 12u);
    return -bitcast<f32>(SKIN_BASE + (code << 13u));
}
