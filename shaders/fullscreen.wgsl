// A triangle covering the screen, at depth z.
fn fullscreen(i: u32, z: f32) -> vec4<f32> {
    var p = array<vec2<f32>, 3>(vec2<f32>(-1.0, -1.0), vec2<f32>(3.0, -1.0), vec2<f32>(-1.0, 3.0));
    return vec4<f32>(p[i], z, 1.0);
}
