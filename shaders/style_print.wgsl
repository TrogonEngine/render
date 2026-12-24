// Large pixels and halftone dots. They go over the finished picture, right
// before it is shown, as temporal filters would smear their pattern.
#include "style_pass.wgsl"
#include "style_color.wgsl"

fn print_scene(p: vec2<f32>, scene: vec3<f32>) -> vec3<f32> {
    let paper = style_paper();
    var c = scene;
    if (style.pixel.x > 0.0) {
        let cell = floor((p + style.pixel_at.xy) / style.pixel.y);
        var sum = vec3<f32>(0.0);
        for (var i = 0; i < 16; i = i + 1) {
            sum += print_at((cell + (vec2<f32>(f32(i & 3), f32(i >> 2)) + 0.5) * 0.25) * style.pixel.y - style.pixel_at.xy);
        }
        sum *= 0.0625;
        if (style.pixel.z > 1.0) {
            // Steps that look even, up to white paper. An ordered pattern of
            // 4x4 pixels hides them. Whole patterns pass before it starts over.
            let steps = style.pixel.z - 1.0;
            let v = sqrt(max(sum, vec3<f32>(0.0)) / paper);
            let q = vec2<u32>(vec2<i32>(cell) & vec2<i32>(3));
            let x = q.x ^ q.y;
            let order = f32(((x & 1u) << 3u) | ((q.y & 1u) << 2u) | (x & 2u) | (q.y >> 1u));
            let s = floor(v * steps + 0.5 + style.pixel.w * ((order + 0.5) / 16.0 - 0.5)) / steps;
            sum = paper * s * s;
        }
        c = mix(c, sum, style.pixel.x);
    }
    if (style.dots.x > 0.0) {
        var area = c;
        var line = 1.0;
        if (style.pixel.x == 0.0) {
            // Dots show the mean of what is about under them.
            let r = style.dots.y * 0.25;
            area = 0.25 * (print_at(p + vec2<f32>(r, r)) + print_at(p + vec2<f32>(-r, r)) + print_at(p + vec2<f32>(r, -r)) + print_at(p + vec2<f32>(-r, -r)));
            // Lines finer than the dots are printed whole, or they would be lost.
            let luma = vec3<f32>(0.2126, 0.7152, 0.0722);
            line = smoothstep(0.2, 0.7, dot(c, luma) / max(dot(area, luma), 0.02 * paper));
        }
        // A little lighter than the scene, as ink on paper looks darker than an
        // even area of the same light.
        area = pow(clamp(area / paper, vec3<f32>(0.0), vec3<f32>(1.0)), vec3<f32>(0.7));
        var dots = vec3<f32>(0.0);
        if (style.dots.z < 1.0) {
            // Black for the dark part of what the inks share, and the rest of
            // each ink. Black alone would make a screen door of every grey.
            let shared_ink = 1.0 - max(area.r, max(area.g, area.b));
            let black = shared_ink * sqrt(shared_ink);
            let ink = (1.0 - area - black) / max(1.0 - black, 1e-4);
            dots = (1.0 - vec3<f32>(dot_ink(p, 0u, ink.r), dot_ink(p, 1u, ink.g), dot_ink(p, 2u, ink.b))) * (1.0 - dot_ink(p, 3u, black));
        }
        if (style.dots.z > 0.0) {
            dots = mix(dots, vec3<f32>(1.0 - dot_ink(p, 3u, 1.0 - dot(area, vec3<f32>(0.2126, 0.7152, 0.0722)))), style.dots.z);
        }
        c = mix(c, dots * (line * paper), style.dots.x);
    }
    return c;
}

fn print_at(p: vec2<f32>) -> vec3<f32> {
    let q = clamp(p, vec2<f32>(0.5), frame.output_size.xy - 0.5);
    return textureSampleLevel(hdr, post_sampler, q / vec2<f32>(textureDimensions(hdr)), 0.0).rgb;
}

// dot_ink is whether the screen of an ink prints at p, so that amount of the
// area is printed. Dots grow until they touch and leave round holes.
fn dot_ink(p: vec2<f32>, ink: u32, amount: f32) -> f32 {
    let t = style.screens[ink];
    let q = 6.2831853 * (vec2<f32>(t.x * p.x - t.y * p.y, t.y * p.x + t.x * p.y) / style.dots.y + t.zw);
    let height = 0.5 * (cos(q.x) + cos(q.y));
    let least = 0.6 / style.dots.y;
    let slope = max(3.1415927 / style.dots.y * length(sin(q)), least);
    // The height above which that share of the area lies, to 1 %.
    let x = 1.0 - 2.0 * amount;
    let level = x * (0.55229455 + x * x * (0.67906203 - 0.23136828 * x * x)) * (1.0 + 0.5 * least);
    return clamp((height - level) / slope + 0.5, 0.0, 1.0);
}
