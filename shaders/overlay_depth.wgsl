// overlay_hidden reports whether the opaque scene covers reverse-Z depth z
// at output pixel p. The scene depth has the internal resolution and
// carries the temporal jitter, so a neighbouring texel may be the one that
// belongs to p: the point is hidden only when all of them are nearer. The including
// shader defines overlay_scene, which loads one texel of the scene depth.
fn overlay_hidden(p: vec2<f32>, z: f32, bias: f32) -> bool {
    let last = vec2<i32>(frame.viewport.xy) - vec2<i32>(1);
    let q = vec2<i32>(floor(p * frame.viewport.xy * frame.output_size.zw));
    var far = 1.0;
    for (var y = -1; y <= 1; y++) {
        for (var x = -1; x <= 1; x++) {
            far = min(far, overlay_scene(clamp(q + vec2<i32>(x, y), vec2<i32>(0), last)));
        }
    }
    return far > z * (1.0 + bias);
}
