// How the picture is encoded between the tone mapper and the anti-aliasing.

fn style_paper() -> f32 { return select(1.0, frame.display.x, frame.display.y > 0.0); }

fn style_decode(c: vec3<f32>) -> vec3<f32> {
    if (style.info.x == 0u || frame.temporal_upscale == 3u) { return c; }
    if (frame.temporal_upscale == 2u) {
        return select(pow((c + 0.055) / 1.055, vec3<f32>(2.4)), c / 12.92, c <= vec3<f32>(0.04045));
    }
    return c * c;
}

fn style_encode(linear: vec3<f32>) -> vec4<f32> {
    var c = max(linear, vec3<f32>(0.0));
    if (style.info.x > 0u && frame.temporal_upscale != 3u) {
        if (frame.temporal_upscale == 2u) {
            c = select(1.055 * pow(c, vec3<f32>(1.0 / 2.4)) - 0.055, c * 12.92, c <= vec3<f32>(0.0031308));
        } else {
            c = sqrt(c);
        }
    }
    return vec4<f32>(c, sqrt(dot(c, vec3<f32>(0.2126, 0.7152, 0.0722))));
}
