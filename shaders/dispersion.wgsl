// What a slab of glass shows when its index of refraction depends on the
// wavelength (the DISPERSION variant of lit.wgsl). It takes the place of
// the single tap at one index. Eight taps share the visible spectrum. Each
// carries the colour of its two observer bands, and together they give the
// scene's colour back unchanged wherever they see the same thing.
#include "spectral.wgsl"

fn dispersed_index(nd: f32, spread: f32, nm: f32) -> f32 {
    // Two-term Cauchy fit to the F, d and C lines (KHR_materials_dispersion).
    return max(1.0, nd + spread * (523655.0 / (nm * nm) - 1.5168));
}

// The composited scene behind the glass at uv, or the environment where
// something nearer or nothing at all is.
fn dispersed_scene(uv: vec2<f32>, depth: f32, sky: vec3<f32>) -> vec3<f32> {
    let pixel = uv * frame.viewport.xy - 0.5;
    let base = floor(pixel);
    let part = pixel - base;
    var c = vec3<f32>(0.0);
    for (var k = 0u; k < 4u; k++) {
        let corner = vec2<f32>(f32(k & 1u), f32(k >> 1u));
        let at = base + corner;
        let w = mix(1.0 - part, part, corner);
        var seen = sky;
        if (all(at >= vec2<f32>(0.0)) && all(at < frame.viewport.xy)) {
            let scene = textureLoad(rt_reflections, vec2<i32>(at), 0);
            if (scene.a < depth) { seen = scene.rgb; }
        }
        c += seen * (w.x * w.y);
    }
    return c;
}

// face points to the viewer, v too. thickness is along face.
fn dispersed(p: vec3<f32>, clip: vec4<f32>, v: vec3<f32>, face: vec3<f32>, nd: f32, spread: f32, thickness: f32,
    rough: f32, layer: i32, probe: u32, intensity: f32) -> vec3<f32> {
    let cosine = abs(dot(face, v));
    // Shift the wavelengths from pixel to pixel within their bands, so that
    // a wide spread blends instead of showing eight copies of an edge.
    let noise = fract(52.9829189 * fract(dot(floor(clip.xy), vec2<f32>(0.06711056, 0.00583715))));
    var sum = vec3<f32>(0.0);
    for (var k = 0u; k < 8u; k++) {
        let eta = 1.0 / dispersed_index(nd, spread, 390.0 + 40.0 * (f32(k) + noise));
        let through = -eta * v + (eta * cosine - sqrt(max(0.0, 1.0 - eta * eta * (1.0 - cosine * cosine)))) * face;
        let path = thickness / max(0.05, abs(dot(face, through)));
        var look = through;
        if (layer > 0) { look = box_project(p, through, frame.probes[probe - 1u]); }
        var seen = textureSampleLevel(env_specular, clamp_sampler, look, layer, rough * frame.env.z).rgb * intensity;
        if (path > 0.0 && frame.camera_pos.w < 0.5) {
            let at = frame.view_proj * vec4<f32>(p + through * path, 1.0);
            var uv = at.xy / max(at.w, 0.00001) * vec2<f32>(0.5, -0.5) + 0.5;
            if (at.w > 0.0 && all(uv >= vec2<f32>(0.0)) && all(uv < vec2<f32>(1.0))) {
                // Frosted glass scatters the taps over its cone.
                let radius = min(8.0, rough * rough * path * abs(frame.proj[1].y) * frame.viewport.y * 0.25 / at.w);
                let turn = 2.3999632 * (f32(k) + 8.0 * noise);
                uv += vec2<f32>(cos(turn), sin(turn)) * radius * sqrt((f32((k * 5u) & 7u) + 0.5) / 8.0) / frame.viewport.xy;
                seen = dispersed_scene(uv, clip.z, seen);
            }
        }
        seen *= exp(-material.transmission.rgb * path);
        for (var band = 2u * k; band < 2u * k + 2u; band++) {
            sum += spectral_response(band) * (dot(seen, spectral_basis(band)) / 16.0);
        }
    }
    // A saturated edge can leave the displayable colours.
    return max(sum, vec3<f32>(0.0));
}
