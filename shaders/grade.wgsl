// Work in display-linear colour after AA, before grain, HUD and sRGB.
// Reuse the centre's low-frequency bloom and clamp all scene reads to the
// active rectangle, even when the texture is larger than the viewport.
fn grade_tap(pixel: vec2<f32>, glow: vec3<f32>) -> vec3<f32> {
    let p = clamp(pixel, vec2<f32>(0.5), frame.viewport.xy - vec2<f32>(0.5));
    let scene = textureSampleLevel(hdr, post_sampler, target_uv(p), 0.0).rgb;
    return aces(mix(scene, glow, frame.post.x) * gain(p * frame.viewport.zw));
}

fn grade_scene(center: vec3<f32>, uv: vec2<f32>, glow: vec3<f32>) -> vec3<f32> {
    let p = uv * frame.viewport.xy;
    var rgb = center;
    if (frame.bright_grade.w > 0.0) {
        let neighbours = grade_tap(p + vec2<f32>(1.0, 0.0), glow)
                       + grade_tap(p - vec2<f32>(1.0, 0.0), glow)
                       + grade_tap(p + vec2<f32>(0.0, 1.0), glow)
                       + grade_tap(p - vec2<f32>(0.0, 1.0), glow);
        let detail = clamp(center - neighbours * 0.25, vec3<f32>(-0.08), vec3<f32>(0.08));
        rgb += detail * frame.bright_grade.w;
    }
    if (frame.balance.w > 0.0) {
        // Offset grows cubically toward the corners. The centre is fixed.
        let axis = (uv * 2.0 - 1.0) * frame.output_size.xy / length(frame.output_size.xy);
        let d = axis * dot(axis, axis) * frame.balance.w * frame.viewport.xy * frame.output_size.zw;
        let red = grade_tap(p + d, glow).r;
        let blue = grade_tap(p - d, glow).b;
        rgb += vec3<f32>(red - center.r, 0.0, blue - center.b);
    }

    let luma = vec3<f32>(0.2126, 0.7152, 0.0722);
    let y = clamp(dot(rgb, luma), 0.0, 1.0);
    let dark = 1.0 - smoothstep(0.0, 0.5, y);
    let light = smoothstep(0.5, 1.0, y);
    let gains = frame.dark_grade.rgb * dark + frame.mid_grade.rgb * (1.0 - dark - light)
              + frame.bright_grade.rgb * light;
    rgb = clamp(rgb * frame.balance.rgb * (vec3<f32>(1.0) + gains), vec3<f32>(0.0), vec3<f32>(1.0));
    rgb += frame.dark_grade.w * (2.0 * rgb - 1.0) * rgb * (1.0 - rgb);
    rgb = mix(vec3<f32>(dot(rgb, luma)), rgb, 1.0 + frame.mid_grade.w);
    return clamp(rgb, vec3<f32>(0.0), vec3<f32>(1.0));
}
