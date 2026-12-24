// The second directional light: frame.moon_dir (w its cascades, 0 without
// shadows), frame.moon_color (w the size of its disc) and, for the shadow
// maps, the sun's slices of the view with projections of its own.
fn moon_cascade(world: vec3<f32>, n: vec3<f32>, c: u32, spin: vec2<f32>) -> f32 {
    let texel = frame.cascade_texel[c];
    let span = frame.cascade_depth[c];
    let p = frame.moon_cascades[c] * vec4<f32>(world + n * (frame.shadow.z * texel), 1.0);
    let uv = vec2<f32>(p.x * 0.5 + 0.5, 0.5 - p.y * 0.5);
    let depth = p.z + min(frame.shadow.y, texel / span);
    if (!in_map(uv, depth)) {
        return 1.0;
    }
    let layer = frame.light_extra.w + c;
    // The receiver's own plane in the map, as for the sun (cascade_sample).
    let projected = (frame.moon_cascades[c] * vec4<f32>(n, 0.0)).xyz;
    let normal = projected.xy * (0.5 * texel / frame.shadow.x);
    let cosine = projected.z * span;
    let scale = texel / (span * max(0.12, abs(cosine)));
    let slope = vec2<f32>(-normal.x, normal.y) * select(-scale, scale, cosine >= 0.0);
    var radius = 1.0;
    if (frame.moon_color.w > 0.0) {
        let search = clamp(frame.moon_color.w * 8.0 / texel, 1.5, MAX_FILTER_TEXELS);
        let b = blockers(uv, layer, depth, search, spin, slope);
        if (b.y == 0.0) {
            return 1.0;
        }
        radius = soft_radius(frame.moon_color.w * (b.x - depth) * span / texel);
    }
    return shadow_filter(uv, layer, depth, radius, spin, slope);
}

fn moon_shadow(world: vec3<f32>, n: vec3<f32>, view_dist: f32, spin: vec2<f32>) -> f32 {
    let count = u32(frame.moon_dir.w);
    var near = 0.0;
    for (var c = 0u; c < count; c++) {
        let far = frame.cascade_splits[c];
        if (view_dist <= far) {
            let shade = moon_cascade(world, n, c, spin);
            if (c + 1u < count) {
                let start = far - (far - near) * frame.cluster_z.w;
                if (view_dist <= start) {
                    return shade;
                }
                return mix(shade, moon_cascade(world, n, c + 1u, spin), smoothstep(start, far, view_dist));
            }
            return mix(shade, 1.0, smoothstep(mix(near, far, 0.87), far, view_dist));
        }
        near = far;
    }
    return 1.0;
}

// moon_light is what of it reaches a surface.
fn moon_light(world: vec3<f32>, n: vec3<f32>, view_dist: f32, spin: vec2<f32>) -> vec3<f32> {
    if (!any(frame.moon_color.rgb > vec3<f32>(0.0)) || !shares_channel(frame.light_extra.z)) {
        return vec3<f32>(0.0);
    }
    return frame.moon_color.rgb * (moon_shadow(world, n, view_dist, spin) * moon_cloud_visibility(world));
}
