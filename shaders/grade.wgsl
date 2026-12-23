// Work in display-linear colour after AA, before grain, HUD and sRGB.
// Reuse the centre's bloom and air integral. Comparing a fogged centre
// against unfogged taps sharpens the haze itself, even on a uniform wall.
fn grade_tap(pixel: vec2<f32>, glow: vec3<f32>, air: vec4<f32>) -> vec3<f32> {
    let p = clamp(pixel, vec2<f32>(0.5), frame.viewport.xy - vec2<f32>(0.5));
    let scene = textureSampleLevel(hdr, post_sampler, target_uv(p), 0.0).rgb;
    let light = mix(scene, glow, frame.post.x)*air.w + air.rgb;
    return tone_map(light * gain(p * frame.viewport.zw));
}

fn grade_scene(center: vec3<f32>, uv: vec2<f32>, glow: vec3<f32>, air: vec4<f32>, focus: f32) -> vec3<f32> {
    let p = uv * frame.viewport.xy;
    var rgb = center;
    if (frame.bright_grade.w > 0.0 && focus > 0.0) {
        let left = grade_tap(p - vec2<f32>(1.0, 0.0), glow, air);
        let right = grade_tap(p + vec2<f32>(1.0, 0.0), glow, air);
        let up = grade_tap(p - vec2<f32>(0.0, 1.0), glow, air);
        let down = grade_tap(p + vec2<f32>(0.0, 1.0), glow, air);
        let neighbours = left+right+up+down;
        // Reduce overshoot at silhouettes and bulbs. Keep fine relief on
        // stone and textiles, and respect deliberate lens defocus.
        let spread = max(max(left,right),max(up,down))-min(min(left,right),min(up,down));
        let limit = mix(0.064,0.012,smoothstep(0.14,0.65,max(spread.r,max(spread.g,spread.b))));
        let detail = clamp(center - neighbours * 0.25, vec3<f32>(-limit), vec3<f32>(limit));
        rgb += detail * (frame.bright_grade.w*focus);
    }
    if (frame.balance.w > 0.0) {
        // Offset grows cubically toward the corners. The centre is fixed.
        let axis = (uv * 2.0 - 1.0) * frame.output_size.xy / length(frame.output_size.xy);
        let d = axis * dot(axis, axis) * frame.balance.w * frame.viewport.xy * frame.output_size.zw;
        let red = grade_tap(p + d, glow, air).r;
        let blue = grade_tap(p - d, glow, air).b;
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
