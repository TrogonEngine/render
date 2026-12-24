// Shades the surface of a liquid: what is behind it, bent and dimmed by its
// colour, the sky and the lights that it mirrors, and foam.
#include "frame.wgsl"
#include "lit_pass.wgsl"
#include "liquid_pass.wgsl"
#include "liquid_look.wgsl"
#include "liquid_view.wgsl"
#include "fog.wgsl"
#include "reflection_direction.wgsl"

@vertex
fn vs_main(@builtin(vertex_index) i: u32) -> @builtin(position) vec4<f32> {
    return liquid_rect(i);
}

fn liquid_point(pixel: vec2<i32>) -> vec4<f32> {
    let d = textureLoad(liquid_depth, clamp(pixel, vec2<i32>(0), vec2<i32>(frame.viewport.xy) - 1), 0);
    if (d <= 0.0) { return vec4<f32>(0.0); }
    return vec4<f32>(liquid_ray(vec2<f32>(pixel) + 0.5) * (LIQUID_NEAR / d), 1.0);
}

// The difference to the side where the surface goes on.
fn liquid_edge(here: vec3<f32>, a: vec4<f32>, b: vec4<f32>) -> vec3<f32> {
    let da = a.xyz - here;
    let db = here - b.xyz;
    if (a.w == 0.0 && b.w == 0.0) { return vec3<f32>(0.0); }
    if (b.w == 0.0 || (a.w > 0.0 && abs(da.z) < abs(db.z))) { return da; }
    return db;
}

fn liquid_sun(p: vec3<f32>, away: f32) -> f32 {
    var c = 0u;
    while (c < frame.counts.y && away > frame.cascade_splits[c]) { c++; }
    if (frame.sun_dir.w <= 0.0 || c >= frame.counts.y) { return 1.0; }
    let clip = frame.cascades[c] * vec4<f32>(p, 1.0);
    let uv = vec2<f32>(0.5 + 0.5 * clip.x, 0.5 - 0.5 * clip.y);
    if (any(uv < vec2<f32>(0.0)) || any(uv > vec2<f32>(1.0)) || clip.z < 0.0 || clip.z > 1.0) { return 1.0; }
    return textureSampleCompareLevel(shadow_map, shadow_sampler, uv, i32(c), clip.z + frame.shadow.y);
}

fn liquid_glint(n: vec3<f32>, v: vec3<f32>, l: vec3<f32>, rough: f32) -> f32 {
    let nl = dot(n, l);
    if (nl <= 0.0) { return 0.0; }
    let h = normalize(v + l);
    let a = rough * rough;
    let nh = max(dot(n, h), 0.0);
    let q = nh * nh * (a * a - 1.0) + 1.0;
    let f = 0.02 + 0.98 * pow(1.0 - max(dot(v, h), 0.0), 5.0);
    return min(a * a / max(q * q, 1e-9) * f * 0.25 * nl / max(max(dot(n, v), nl), 0.1), 60.0);
}

fn liquid_hash(p: vec3<f32>) -> vec3<f32> {
    let q = vec3<f32>(dot(p, vec3<f32>(127.1, 311.7, 74.7)), dot(p, vec3<f32>(269.5, 183.3, 246.1)), dot(p, vec3<f32>(113.5, 271.9, 124.6)));
    return fract(sin(q) * 43758.547);
}

// Bubbles of uneven size: the distance to the nearest of scattered points.
fn liquid_bubbles(p: vec3<f32>) -> f32 {
    let base = floor(p);
    var best = 1.0;
    for (var k = 0; k < 27; k++) {
        let c = base + vec3<f32>(vec3<i32>(k % 3, (k / 3) % 3, k / 9) - 1);
        let d = c + liquid_hash(c) - p;
        best = min(best, dot(d, d));
    }
    return sqrt(best);
}

struct LiquidPixel {
    @location(0) color: vec4<f32>,
    // What is drawn later sorts against the surface, as if it were solid.
    @builtin(frag_depth) depth: f32,
};

@fragment
fn fs_main(@builtin(position) pos: vec4<f32>) -> LiquidPixel {
    let pixel = vec2<i32>(pos.xy);
    let here = liquid_point(pixel);
    if (here.w == 0.0) { discard; }
    let dx = liquid_edge(here.xyz, liquid_point(pixel + vec2<i32>(1, 0)), liquid_point(pixel - vec2<i32>(1, 0)));
    let dy = liquid_edge(here.xyz, liquid_point(pixel - vec2<i32>(0, 1)), liquid_point(pixel + vec2<i32>(0, 1)));
    let side = cross(dx, dy);
    let toward = normalize(-here.xyz); // to the eye
    var bent = toward;
    if (dot(side, side) > 1e-20) { bent = normalize(side); }
    if (dot(bent, toward) < 0.0) { bent = -bent; }
    // The rim of a sphere would mirror and bend like nothing else around it.
    let lean = 0.25;
    if (dot(bent, toward) < lean) { bent = normalize(bent + toward * (lean - dot(bent, toward))); }
    let uv = pos.xy * frame.viewport.zw;
    let thick = textureSampleLevel(liquid_thick, clamp_sampler, uv * frame.viewport.xy * 0.5 / vec2<f32>(textureDimensions(liquid_thick)), 0.0).xy;
    let depth = thick.x;

    let to_world = transpose(mat3x3<f32>(frame.view[0].xyz, frame.view[1].xyz, frame.view[2].xyz));
    let n = to_world * bent;
    let v = to_world * toward;
    let world = frame.camera_pos.xyz + to_world * here.xyz;

    // Snell's law, for water in air.
    let cosine = dot(bent, toward);
    let eta = 0.7502;
    let k = sqrt(max(0.0, 1.0 - eta * eta * (1.0 - cosine * cosine)));
    let into = -eta * toward + (eta * cosine - k) * bent;
    // A thin stream bends light on its way out too, and shows what is far aside.
    let through = here.xyz + into * min(depth + 0.3 * exp(-4.0 * depth), 1.5);
    let clip = frame.proj * vec4<f32>(through, 1.0);
    var behind_uv = clamp(vec2<f32>(0.5 + 0.5 * clip.x / clip.w, 0.5 - 0.5 * clip.y / clip.w), vec2<f32>(0.0), vec2<f32>(1.0));
    var behind = vec2<i32>(behind_uv * (frame.viewport.xy - 1.0));
    // Not what stands in front of the liquid.
    if (liquid_away(behind, textureLoad(liquid_scene, behind, 0).a) < -here.z) { behind = pixel; }
    let scene = textureLoad(liquid_scene, behind, 0).rgb;

    let ambient = textureSampleLevel(env_irradiance, clamp_sampler, vec3<f32>(0.0, 1.0, 0.0), 0, 0.0).rgb * frame.env.x;
    let sunlit = liquid_sun(world, -here.z);
    let l = -frame.sun_dir.xyz;
    let sun = frame.sun_color.rgb * sunlit;
    var glint = sun * liquid_glint(n, v, l, liquid.look.z);
    var lamp = vec3<f32>(0.0);
    for (var i = 0u; i < min(frame.counts.x, 8u); i++) {
        let d = lights[i].position_range.xyz - world;
        let d2 = max(dot(d, d), 1e-3);
        let f = d2 / (lights[i].position_range.w * lights[i].position_range.w);
        if (f >= 1.0 || lights[i].direction_type.w > 0.5) { continue; }
        let light = lights[i].color_shadow.rgb * ((1.0 - f * f) * (1.0 - f * f) / d2);
        glint += light * liquid_glint(n, v, d / sqrt(d2), max(liquid.look.z, 0.1));
        lamp += light * 0.25;
    }
    let up = 0.5 + 0.5 * n.y;
    let soft = ambient * (0.35 + 0.65 * up) + sun * (0.25 + 0.35 * max(dot(n, l), 0.0)) + lamp;
    let clear = exp(-liquid.absorb.rgb * depth);
    let milk = 1.0 - exp(-liquid.absorb.w * depth);
    let refracted = mix(scene * clear, liquid.body.rgb * soft, milk);

    let fresnel = 0.02 + 0.98 * pow(1.0 - cosine, 5.0);
    let ray = reflected_direction(-v, n);
    let sky = textureSampleLevel(env_specular, clamp_sampler, ray, 0, frame.env.z * liquid.look.z).rgb * frame.env.x;
    var color = mix(refracted, sky, fresnel) + glint;

    // Bubbles break up the edge of foam.
    let froth = 1.0 - exp(-thick.y / max(liquid.look.x, 1e-4) * 0.9);
    let foam = smoothstep(0.1, 0.9, froth + (liquid_bubbles(world * 45.0) - 0.5) * 0.35 * froth);
    color = mix(color, 0.86 * soft * 1.25, foam * 0.92);

    let mist = fog_cover(-v, length(here.xyz));
    if (frame.fog.x > 0.0) { color = mix(color, fog_light(-v), mist); }
    // The thin rim of a puddle fades out.
    let place = frame.proj * here;
    return LiquidPixel(vec4<f32>(color, max(foam, smoothstep(0.05, 1.3, depth / liquid.look.x))), clamp(place.z / place.w, 0.0, 1.0));
}

// The same surface for the depth that fog, focus and particles read, where
// that is not the depth the colour pass wrote.
@fragment
fn fs_depth(@builtin(position) pos: vec4<f32>) -> @builtin(frag_depth) f32 {
    let here = liquid_point(vec2<i32>(pos.xy));
    if (here.w == 0.0) { discard; }
    let place = frame.proj * here;
    return clamp(place.z / place.w, 0.0, 1.0);
}
