// Four taps blur the SSAO noise. Red is the
// ambient occlusion, green the sun's contact shadow.
fn screen_shadows(pos: vec2<f32>) -> vec2<f32> {
    if (frame.env.w < 0.5) {
        return vec2<f32>(1.0);
    }
    // The AO map is a view target: target_uv keeps the taps inside the
    // part the view drew.
    // Reference views sample texel centres. In game views shift half a
    // pixel to cover all 16 rotation phases in four bilinear taps.
    let origin = pos - vec2<f32>(select(0.0, 0.5, game_filters()));
    var s = vec2<f32>(0.0);
    s = s + textureSampleLevel(ao_map, clamp_sampler, target_uv(origin + vec2<f32>(-1.0, -1.0)), 0.0).rg;
    s = s + textureSampleLevel(ao_map, clamp_sampler, target_uv(origin + vec2<f32>(1.0, -1.0)), 0.0).rg;
    s = s + textureSampleLevel(ao_map, clamp_sampler, target_uv(origin + vec2<f32>(-1.0, 1.0)), 0.0).rg;
    s = s + textureSampleLevel(ao_map, clamp_sampler, target_uv(origin + vec2<f32>(1.0, 1.0)), 0.0).rg;
    return s * 0.25;
}
