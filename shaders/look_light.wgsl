// The light that a lens and film spread over the picture: lens flare and
// halation. Both start from the exposed scene at a quarter of its size, and end
// in one texture of half the picture's size that the tone mapper adds.
#include "frame.wgsl"
#include "look_light_pass.wgsl"
#include "fullscreen.wgsl"

@vertex
fn vs_main(@builtin(vertex_index) i: u32) -> @builtin(position) vec4<f32> {
    return fullscreen(i, 0.0);
}

const LUMA: vec3<f32> = vec3<f32>(0.2126, 0.7152, 0.0722);

// exposed is the scene at uv as the tone curve gets it, without vignette.
fn exposed(uv: vec2<f32>) -> vec3<f32> {
    var c = textureSampleLevel(light_scene, light_sampler, target_uv(uv * frame.viewport.xy), 0.0).rgb;
    if (look.info.y == 1u) {
        let size = floor((frame.viewport.xy + 1.0) * 0.5);
        let p = clamp(uv * size, vec2<f32>(0.5), size - 0.5);
        let air = textureSampleLevel(light_air, light_sampler, p / vec2<f32>(textureDimensions(light_air)), 0.0);
        c = c * air.w + air.rgb;
    }
    var gain = frame.env.y;
    if (frame.lens.w > 0.5) { gain *= exp2(textureLoad(light_exposure, vec2<i32>(0), 0).r); }
    return max(c * gain, vec3<f32>(0.0));
}

// fs_small: a quarter of the size. Alpha is the brightness past the flare's
// threshold, taken before averaging so that a small lamp is not lost.
@fragment
fn fs_small(@builtin(position) pos: vec4<f32>) -> @location(0) vec4<f32> {
    var sum = vec4<f32>(0.0);
    for (var i = 0; i < 4; i = i + 1) {
        let at = pos.xy + vec2<f32>(f32(i & 1), f32(i >> 1)) * 0.5 - 0.25;
        let c = min(exposed(at * look.small_size.xy), vec3<f32>(4000.0));
        let y = dot(c, LUMA);
        // A wide glare veils the picture evenly, a point makes ghosts. So the
        // light just past the threshold counts for less than its brightness.
        let over = clamp(y - look.flare.y, 0.0, 1000.0);
        var light = over * over / (over + 12.0);
        // The sky draws the sun far darker than it is. What still shows of it
        // counts for more, so it goes with clouds, fog and houses before it.
        let off = (at * look.small_size.xy - look.flare_sun.xy) * vec2<f32>(frame.output_size.x * frame.output_size.w, 1.0);
        if (length(off) < look.flare_sun.z) { light *= look.flare_sun.w; }
        sum += vec4<f32>(c, light);
    }
    return sum * 0.25;
}

fn small_at(p: vec2<f32>) -> vec4<f32> {
    let drawn = 1.0 / look.small_size.xy;
    return textureSampleLevel(light_from, light_sampler, clamp(p, vec2<f32>(0.5), drawn - 0.5) * look.small_size.zw, 0.0);
}

// Halation. Light that passes the film reflects from its back and exposes it
// again from behind, red the most and the widest. So the glow is what bright
// parts spread, less what they had themselves.

// back is the light that gets through the film: past the threshold, and
// levelling off, as the film does.
fn back(c: vec3<f32>) -> vec3<f32> {
    let over = max(c - look.halation.w, vec3<f32>(0.0));
    return over / (1.0 + over / 12.0);
}

fn spread(pos: vec2<f32>, along: vec2<f32>, first: bool) -> vec3<f32> {
    let sigma = look.halation_spread.xyz;
    let steps = i32(look.halation_spread.w);
    let each = 2.6 * sigma.x / f32(steps);
    var sum = vec3<f32>(0.0);
    var total = vec3<f32>(0.0);
    for (var i = -steps; i <= steps; i = i + 1) {
        let d = f32(i) * each;
        let w = exp(-0.5 * d * d / (sigma * sigma));
        var c = small_at(pos + along * d).rgb;
        if (first) { c = back(c); }
        sum += w * c;
        total += w;
    }
    return sum / total;
}

@fragment
fn fs_across(@builtin(position) pos: vec4<f32>) -> @location(0) vec4<f32> {
    return vec4<f32>(spread(pos.xy, vec2<f32>(1.0, 0.0), true), 1.0);
}

@fragment
fn fs_down(@builtin(position) pos: vec4<f32>) -> @location(0) vec4<f32> {
    let p = pos.xy * look.glow_size.xy / look.small_size.xy;
    let wide = spread(p, vec2<f32>(0.0, 1.0), false);
    let drawn = 1.0 / look.small_size.xy;
    let own = back(textureSampleLevel(light_more, light_sampler, clamp(p, vec2<f32>(0.5), drawn - 0.5) * look.small_size.zw, 0.0).rgb);
    return vec4<f32>(max(wide - 0.5 * own, vec3<f32>(0.0)) * look.halation.rgb, 1.0);
}
