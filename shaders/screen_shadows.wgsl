// Four bilinear taps over a 4x4 block: blurs the SSAO noise. Red is the
// ambient occlusion, green the sun's contact shadow.
fn screen_shadows(pos: vec2<f32>) -> vec2<f32> {
    if (frame.env.w < 0.5) {
        return vec2<f32>(1.0);
    }
    // The AO map is a view target: target_uv keeps the taps inside the
    // part the view drew.
    // Fragment centres already lie on texel centres. Shift the origin
    // half a pixel so each bilinear tap averages four neighbouring texels,
    // covering every phase of the 4x4 SSAO and contact-shadow pattern.
    let origin = pos - vec2<f32>(0.5);
    var s = vec2<f32>(0.0);
    s = s + textureSampleLevel(ao_map, clamp_sampler, target_uv(origin + vec2<f32>(-1.0, -1.0)), 0.0).rg;
    s = s + textureSampleLevel(ao_map, clamp_sampler, target_uv(origin + vec2<f32>(1.0, -1.0)), 0.0).rg;
    s = s + textureSampleLevel(ao_map, clamp_sampler, target_uv(origin + vec2<f32>(-1.0, 1.0)), 0.0).rg;
    s = s + textureSampleLevel(ao_map, clamp_sampler, target_uv(origin + vec2<f32>(1.0, 1.0)), 0.0).rg;
    return s * 0.25;
}
