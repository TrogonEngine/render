// The colour pictures of lights (light_image.go), in the shared lighting
// buffer: at frame.light_extra.x two rows per picture, then their texels.
fn light_image_texel(at: u32) -> vec3<f32> {
    let cell = ltc_table[at >> 2u];
    let k = at & 3u;
    let word = select(select(cell.x, cell.y, k == 1u), select(cell.z, cell.w, k == 3u), k >= 2u);
    let scale = exp2(f32(word >> 27u) - 24.0);
    return vec3<f32>(f32(word & 511u), f32((word >> 9u) & 511u), f32((word >> 18u) & 511u)) * scale;
}

// One level of the frame whose texels start at first, bilinearly.
fn light_image_level(first: u32, bits: u32, level: u32, uv: vec2<f32>, wrap: bool) -> vec3<f32> {
    let whole = 1u << bits;
    let size = whole >> level;
    // The levels before it hold (4^bits - size^2) * 4/3 texels.
    let base = first + (whole * whole - size * size) / 3u * 4u;
    let last = i32(size) - 1;
    let st = uv * f32(size) - 0.5;
    let low = floor(st);
    let part = st - low;
    let a = vec2<i32>(low);
    var x = clamp(vec2<i32>(a.x, a.x + 1), vec2<i32>(0), vec2<i32>(last));
    if (wrap) {
        x = vec2<i32>(a.x, a.x + 1) & vec2<i32>(last);
    }
    let y = clamp(vec2<i32>(a.y, a.y + 1), vec2<i32>(0), vec2<i32>(last)) * i32(size);
    return mix(mix(light_image_texel(base + u32(y.x + x.x)), light_image_texel(base + u32(y.x + x.y)), part.x),
               mix(light_image_texel(base + u32(y.y + x.x)), light_image_texel(base + u32(y.y + x.y)), part.x), part.y);
}

// light_image is picture index (from one) at uv over the picture's mean,
// blurred by a Gaussian whose sigma is blur of the picture's side.
fn light_image(index: u32, uv: vec2<f32>, blur: f32, wrap: bool) -> vec3<f32> {
    let row = frame.light_extra.x + (index - 1u) * 2u;
    let head = ltc_table[row];
    let lod = clamp(log2(max(blur, 1e-6) / 0.6) + f32(head.w), 0.0, f32(head.w));
    let level = u32(lod);
    let part = lod - f32(level);
    let fade = bitcast<f32>(head.z);
    var color = light_image_level(head.x, head.w, level, uv, wrap);
    if (part > 0.0) {
        color = mix(color, light_image_level(head.x, head.w, level + 1u, uv, wrap), part);
    }
    if (fade > 0.0) {
        var next = light_image_level(head.y, head.w, level, uv, wrap);
        if (part > 0.0) {
            next = mix(next, light_image_level(head.y, head.w, level + 1u, uv, wrap), part);
        }
        color = mix(color, next, fade);
    }
    return color * bitcast<vec3<f32>>(ltc_table[row + 1u].xyz);
}

// projected_image is what a spot or point light sends along -dir. A spot's
// picture covers its cone, upright; a point light's is a panorama around
// its direction, whose bottom edge is where it points. width is what the
// picture is seen through: a pixel, over the distance to the light.
fn projected_image(light: Light, index: u32, dir: vec3<f32>, width: f32) -> vec3<f32> {
    let axis = light.direction_type.xyz;
    let basis = select(vec3<f32>(0.0, 1.0, 0.0), vec3<f32>(0.0, 0.0, 1.0), abs(axis.y) > 0.99);
    let right = normalize(cross(axis, basis));
    let q = vec2<f32>(dot(-dir, right), dot(dir, cross(right, axis)));
    let c = clamp(dot(-dir, axis), -1.0, 1.0);
    if (light.direction_type.w < 0.5) {
        let uv = vec2<f32>(fract(atan2(q.y, q.x + 1e-9) / 6.2831853 + 1.0), 1.0 - acos(c) / 3.14159265);
        return light_image(index, uv, width * 0.5 / 3.14159265, true);
    }
    let co = light.cone.x;
    let scale = 0.5 * co / (max(c, 1e-3) * sqrt(max(1e-6, 1.0 - co * co)));
    return light_image(index, clamp(q * scale + 0.5, vec2<f32>(0.0), vec2<f32>(1.0)), width * 0.5 * scale, false);
}
