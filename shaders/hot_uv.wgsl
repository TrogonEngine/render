// hot_uv is where the light at uv comes from through hot air (heat_haze.wgsl).
// What stands before the air stays where it is, and is not drawn into what is
// behind.
fn hot_uv(uv: vec2<f32>) -> vec2<f32> {
    if (look.heat.x == 0.0) { return uv; }
    let size = 1.0 / look.heat_size.xy;
    let h = textureSampleLevel(look_heat, post_sampler, clamp(uv * size, vec2<f32>(0.5), size - 0.5) * look.heat_size.zw, 0.0);
    if (h.w <= 1e-4) { return uv; }
    let air = h.z / h.w;
    let own = lens_distance(lens_clip(uv, lens_depth(uv)));
    if (own <= air) { return uv; }
    // Never far enough to tear the picture.
    let shift = h.xy / (1.0 + length(h.xy) * 40.0) * vec2<f32>(frame.output_size.y * frame.output_size.z, -1.0);
    // Light bends at the air, so what is right behind it hardly moves. And
    // something nearer than what is at uv is there only if its own, shorter
    // way leads to it. Without that, a post close behind the air would smear
    // over the sky beside it.
    var part = 1.0 - air / own;
    for (var i = 0; i < 4; i = i + 1) {
        let to = clamp(uv + shift * part, vec2<f32>(0.0), vec2<f32>(1.0));
        let most = 1.0 - air / lens_distance(lens_clip(to, lens_depth(to)));
        if (most >= part * 0.98) { return to; }
        part = max(most, 0.0);
        if (part <= 0.02) { break; }
    }
    return uv;
}

// hot_scene is the scene there. Shifts are parts of a pixel.
fn hot_scene(uv: vec2<f32>) -> vec3<f32> {
    if (look.heat.x == 0.0) { return textureLoad(hdr, vec2<i32>(uv * frame.viewport.xy), 0).rgb; }
    return textureSampleLevel(hdr, post_sampler, target_uv(uv * frame.viewport.xy), 0.0).rgb;
}
