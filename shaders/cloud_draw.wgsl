// Painted clouds in the view: marched at half its size (fs_march), blended
// with the last frame (fs_blend) and laid over the scene (fs_draw).
#include "frame.wgsl"
#include "cloud_cover.wgsl"
#include "cloud_depth.wgsl"
#include "fullscreen.wgsl"

@vertex
fn vs_main(@builtin(vertex_index) i: u32) -> @builtin(position) vec4<f32> {
    return fullscreen(i, 0.0);
}

fn view_ray(uv: vec2<f32>) -> vec3<f32> {
    let near = frame.inv_proj * vec4<f32>(uv.x * 2.0 - 1.0, 1.0 - uv.y * 2.0, 1.0, 1.0);
    return normalize((vec4<f32>(near.xyz / near.w, 0.0) * frame.view).xyz);
}

// The air in front of the clouds, from the table of the physical sky.
fn cloud_veil(uv: vec2<f32>, distance: f32) -> vec4<f32> {
    let z = sqrt(min(distance * clouds.moon_light.w / 128.0, 1.0)) * 32.0 - 1.0;
    let near = floor(z);
    let b = veil_slice(uv, min(near + 1.0, 31.0));
    if (near < 0.0) { return b * (z + 1.0) * (z + 1.0); }
    return mix(veil_slice(uv, near), b, z - near);
}

fn veil_slice(uv: vec2<f32>, slice: f32) -> vec4<f32> {
    let tile = vec2<f32>(slice % 8.0, floor(slice / 8.0));
    let at = (tile * 32.0 + clamp(uv * 32.0, vec2<f32>(0.5), vec2<f32>(31.5))) / vec2<f32>(256.0, 128.0);
    return textureSampleLevel(cloud_other, cloud_clamp, at, 0.0);
}

@fragment
fn fs_march(@builtin(position) pos: vec4<f32>) -> @location(0) vec4<f32> {
    let size = vec2<i32>(frame.viewport.xy);
    let pixel = min(vec2<i32>(pos.xy) * 2, size - 1);
    let uv = (vec2<f32>(pixel) + 0.5) * frame.viewport.zw;
    let depth = textureLoad(cloud_depth, pixel, 0);
    var limit = 1e9;
    if (depth > 0.0) {
        let at = frame.inv_proj * vec4<f32>(uv.x * 2.0 - 1.0, 1.0 - uv.y * 2.0, depth, 1.0);
        limit = length(at.xyz / at.w);
    }
    // Interleaved gradient noise, turned by the golden ratio every frame.
    let grain = fract(52.9829189 * fract(dot(floor(pos.xy), vec2<f32>(0.06711056, 0.00583715))) + clouds.moon_dir.w);
    let ray = cloud_march(view_ray(uv), limit, grain);
    var light = ray.light * clouds.eye.w;
    if (clouds.sun_dir.w > 0.0) {
        let veil = cloud_veil(uv, ray.distance);
        light = light * (1.0 - veil.a) + veil.rgb * (frame.env.x * (1.0 - ray.through));
    }
    return vec4<f32>(light, ray.through);
}

@fragment
fn fs_blend(@builtin(position) pos: vec4<f32>) -> @location(0) vec4<f32> {
    let pixel = vec2<i32>(pos.xy);
    let last = vec2<i32>(textureDimensions(cloud_other)) - 1;
    let now = textureLoad(cloud_other, pixel, 0);
    if (clouds.sun_low.w <= 0.0) { return now; }
    // The spread of the clouds around bounds what the last frame may say.
    var mean = vec4<f32>(0.0);
    var square = vec4<f32>(0.0);
    for (var y = -1; y <= 1; y++) {
        for (var x = -1; x <= 1; x++) {
            let c = textureLoad(cloud_other, clamp(pixel + vec2<i32>(x, y), vec2<i32>(0), last), 0);
            mean += c / 9.0;
            square += c * c / 9.0;
        }
    }
    let spread = sqrt(max(square - mean * mean, vec4<f32>(0.0))) * 1.6 + 0.004 * abs(mean);
    let dir = view_ray((vec2<f32>(min(pixel * 2, vec2<i32>(frame.viewport.xy) - 1)) + 0.5) * frame.viewport.zw);
    // Clouds have no one distance. This is where most of them start.
    let base = cloud_cross(dir.y, clouds.layer.x);
    let roof = cloud_cross(dir.y, clouds.layer.x + clouds.layer.y);
    var d = 0.2 * clouds.layer.y;
    if (clouds.eye.y < clouds.layer.x) {
        d = select(clouds.look.x, base.y, base.y > 0.0) + 0.1 * clouds.layer.y;
    } else if (clouds.eye.y > clouds.layer.x + clouds.layer.y) {
        d = select(clouds.look.x, roof.x, roof.x > 0.0) + 0.3 * clouds.layer.y;
    }
    let p = clouds.eye.xyz + dir * min(d, clouds.look.x) - vec3<f32>(clouds.shade.z, 0.0, clouds.shade.w);
    let clip = clouds.prior * vec4<f32>(p, 1.0);
    if (clip.w <= 0.0) { return now; }
    let uv = vec2<f32>(0.5, -0.5) * clip.xy / clip.w + 0.5;
    if (any(uv < vec2<f32>(0.0)) || any(uv > vec2<f32>(1.0))) { return now; }
    // A texel stands for the first of its four pixels.
    let at = (uv * frame.viewport.xy + 0.5) * 0.5 / vec2<f32>(last + 1);
    let old = clamp(textureSampleLevel(cloud_last, cloud_clamp, at, 0.0), mean - spread, mean + spread);
    return mix(now, old, clouds.sun_low.w);
}

@fragment
fn fs_draw(@builtin(position) pos: vec4<f32>) -> @location(0) vec4<f32> {
    let size = vec2<i32>(frame.viewport.xy);
    let last = vec2<i32>(textureDimensions(cloud_last)) - 1;
    let pixel = vec2<i32>(pos.xy);
    let depth = textureLoad(cloud_depth, pixel, 0);
    let base = pixel / 2;
    let f = vec2<f32>(pixel % 2) * 0.5;
    var sum = vec4<f32>(0.0);
    var weight = 0.0;
    // Hills against the sky must not take clouds from behind them.
    for (var j = 0; j < 4; j++) {
        let s = vec2<i32>(j & 1, j >> 1);
        let q = min(base + s, last);
        let w = mix(1.0 - f, f, vec2<f32>(s));
        let other = textureLoad(cloud_depth, min(q * 2, size - 1), 0);
        let off = abs(other - depth) / max(max(other, depth), 1e-8);
        let k = (w.x * w.y + 1e-3) * (1.0 - 0.9999 * smoothstep(0.05, 0.3, off));
        sum += k * textureLoad(cloud_last, q, 0);
        weight += k;
    }
    sum /= weight;
    return vec4<f32>(sum.rgb, 1.0 - sum.a);
}
