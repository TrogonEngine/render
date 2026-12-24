// local_gain is what local exposure multiplies the exposed light c at uv with.
// The base is the brightness of the area around, of what is about as bright as
// the pixel (local_exposure.wgsl). It moves toward middle grey, and the
// pixel's difference to it stays.
fn local_gain(c: vec3<f32>, uv: vec2<f32>) -> f32 {
    let l = clamp(log2(max(dot(c, vec3<f32>(0.2126, 0.7152, 0.0722)), 0.000244)), -12.0, 12.0);
    let slice = clamp(l + 12.0, 0.0, 15.0);
    let low = min(floor(slice), 14.0);
    let at = clamp(uv * vec2<f32>(32.0, 18.0), vec2<f32>(0.5), vec2<f32>(31.5, 17.5));
    let size = 1.0 / vec2<f32>(512.0, 18.0);
    let a = textureSampleLevel(look_cells, post_sampler, (at + vec2<f32>(low * 32.0, 0.0)) * size, 0.0).xy;
    let b = textureSampleLevel(look_cells, post_sampler, (at + vec2<f32>(low * 32.0 + 32.0, 0.0)) * size, 0.0).xy;
    let near = mix(a, b, slice - low) + vec2<f32>(l, 1.0) * 0.001;
    let base = near.x / near.y;
    let off = base + 2.474; // from middle grey, 0.18
    let ev = -off * select(look.local_exposure.x, look.local_exposure.y, off > 0.0) + (l - base) * look.local_exposure.z;
    return exp2(clamp(ev, -8.0, 8.0));
}
