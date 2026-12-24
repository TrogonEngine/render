// Clouds painted by a map of coverage, type, height and rain
// (gfx.CloudCover). The shapes follow A. Schneider, "The Real-Time
// Volumetric Cloudscapes of Horizon: Zero Dawn", SIGGRAPH 2015, and the
// light S. Hillaire, "Physically Based Sky, Atmosphere and Cloud Rendering
// in Frostbite", SIGGRAPH 2016. Points are vec3(x, height, z), with the
// height above the curved planet.
#include "cloud_pass.wgsl"

struct CloudRay {
    light: vec3<f32>,
    through: f32,
    distance: f32, // where most of it is
};

struct CloudWeather {
    cover: f32,
    tall: f32, // top above the base, as a share of the layer
    tower: f32,
    rain: f32,
};

fn cloud_paint(at: vec2<f32>) -> vec4<f32> {
    let uv = (at - clouds.place.xy) * clouds.place.zw;
    if (clouds.drift.w > 0.0) { return textureSampleLevel(cloud_map, cloud_tile, uv, 0.0); }
    let t = textureSampleLevel(cloud_map, cloud_clamp, uv, 0.0);
    return select(vec4<f32>(0.0), t, all(uv >= vec2<f32>(0.0)) && all(uv <= vec2<f32>(1.0)));
}

fn cloud_wisps(kind: f32) -> f32 { return smoothstep(0.72, 0.95, kind); }

fn cloud_weather(at: vec2<f32>) -> CloudWeather {
    let t = cloud_paint(at);
    var w: CloudWeather;
    let kind = min(t.g * 3.0, 2.0);
    w.cover = t.r * (1.0 - cloud_wisps(t.g));
    w.tall = mix(mix(0.07, 0.36, min(kind, 1.0)), 1.0, max(kind - 1.0, 0.0)) * mix(0.35, 1.0, t.b);
    w.tower = max(kind - 1.0, 0.0);
    w.rain = t.a * step(0.004, t.r);
    return w;
}

// The noise is a stack of pictures that tiles all ways.
fn cloud_texel(p: vec3<f32>, lod: f32) -> vec4<f32> {
    let z = fract(p.y) * 128.0;
    let k = floor(z);
    let a = textureSampleLevel(cloud_noise, cloud_tile, p.xz, i32(k), lod);
    let b = textureSampleLevel(cloud_noise, cloud_tile, p.xz, (i32(k) + 1) % 128, lod);
    return mix(a, b, z - k);
}

fn cloud_remap(x: f32, lo: f32, hi: f32) -> f32 { return clamp((x - lo) / max(hi - lo, 1e-4), 0.0, 1.0); }

// The density of a cloud, 0 to 1. fine is 0 for a cheap answer.
fn cloud_density(p: vec3<f32>, w: CloudWeather, fine: f32, lod: f32) -> f32 {
    let h = (p.y - clouds.layer.x) / (clouds.layer.y * w.tall);
    if (w.cover <= 0.004 || h <= 0.0 || h >= 1.0) { return 0.0; }
    // Heaps have flat bottoms and round tops. Sheets are even. The tops of
    // towers spread into an anvil.
    let sheet = 1.0 - smoothstep(0.1, 0.25, w.tall);
    let foot = smoothstep(0.0, mix(0.10, 0.2, sheet), h);
    let round = mix(1.0 - h * h, 1.0 - smoothstep(0.9, 1.0, h), w.tower * 0.9);
    let top = mix(round, 1.0 - smoothstep(0.55, 1.0, h), sheet);
    let anvil = w.tower * smoothstep(0.62, 0.86, h) * smoothstep(0.55, 0.95, w.tall);
    let cover = mix(w.cover, sqrt(w.cover), anvil);
    // The wind leans tall clouds over.
    let q = vec3<f32>(p.x - clouds.drift.x, p.y - clouds.drift.z, p.z - clouds.drift.y) * clouds.layer.w;
    let n = cloud_texel(q, lod);
    let billows = dot(n.gba, vec3<f32>(0.625, 0.25, 0.125));
    // Half of the noise is above 0.5 now, so that the share of the sky with
    // clouds follows the map.
    let base = cloud_remap(n.r + 0.35 * (billows - 0.48), 0.50, 0.93);
    let body = base * foot * top;
    let shape = cloud_remap(body, 1.0 - cover, 1.0 - 0.6 * cover);
    if (fine <= 0.0 || body < 0.88 - cover) { return shape; }
    let m = cloud_texel(q * 6.3 + vec3<f32>(0.0, clouds.drift.z * clouds.layer.w * 3.0, 0.0), max(lod + 2.65 - 0.6, 0.0));
    var curl = dot(m.gba, vec3<f32>(0.625, 0.25, 0.125));
    if (fine > 0.98) {
        // Close by there is more to see.
        let c = cloud_texel(q * 21.7 + vec3<f32>(0.0, clouds.drift.z * clouds.layer.w * 9.0, 0.0), max(lod + 3.9, 0.0));
        curl = 0.7 * curl + 0.3 * dot(c.gba, vec3<f32>(0.5, 0.3, 0.2));
    }
    // Wisps at the bottom, billows above.
    let bite = mix(1.0 - curl, curl, clamp(h * 4.0, 0.0, 1.0));
    return cloud_remap(body + (0.44 - bite) * 0.62 * fine * foot, 1.0 - cover, 1.0 - 0.7 * cover);
}

// The height of a point on a ray over the round planet.
fn cloud_height(mu: f32, t: f32) -> f32 {
    return clouds.eye.y + mu * t + (1.0 - mu * mu) * t * t * clouds.look.y;
}

// Where a ray passes a height: on its way down and up, or -1.
fn cloud_cross(mu: f32, height: f32) -> vec2<f32> {
    let a = max((1.0 - mu * mu) * clouds.look.y, 1e-12);
    let c = clouds.eye.y - height;
    let disc = mu * mu - 4.0 * a * c;
    if (disc < 0.0) { return vec2<f32>(-1.0); }
    let q = -0.5 * (mu + select(-1.0, 1.0, mu >= 0.0) * sqrt(disc));
    let x = q / a;
    let y = c / select(q, 1e-12, abs(q) < 1e-12);
    return vec2<f32>(min(x, y), max(x, y));
}

fn cloud_phase(nu: f32, g: f32) -> f32 {
    return (1.0 - g * g) / pow(max(1.0 + g * g - 2.0 * g * nu, 1e-4), 1.5);
}

// Extinction between a point and a light.
fn cloud_depth_to(p: vec3<f32>, dir: vec3<f32>, lod: f32) -> f32 {
    var sum = 0.0;
    var at = 0.0;
    var step = clouds.layer.y * 0.012;
    for (var i = 0; i < 6; i++) {
        let q = p + dir * (at + 0.5 * step);
        if (q.y < clouds.layer.x) { break; }
        sum += cloud_density(q, cloud_weather(q.xz), 0.0, lod) * step;
        at += step;
        step *= 1.9;
    }
    return sum * clouds.layer.z;
}

// What a light does in a cloud after some extinction. Light that has turned
// many times goes deeper and all ways: three rounds of it, after M.
// Wrenninge et al., "Oz: The Great and Volumetric", 2013.
fn cloud_glow(tau: f32, nu: f32) -> f32 {
    var out = 0.0;
    var much = 1.0;
    var dim = 1.0;
    var g = 1.0;
    for (var i = 0; i < 4; i++) {
        let phase = mix(cloud_phase(nu, 0.78 * g), cloud_phase(nu, -0.32 * g), 0.32);
        out += much * phase * exp(-tau * dim);
        much *= 0.66;
        dim *= 0.36;
        g *= 0.55;
    }
    return 0.32 * out;
}

// Lightning in the clouds. The light finds its way around what is dense.
fn cloud_flash(p: vec3<f32>, lod: f32) -> vec3<f32> {
    var sum = vec3<f32>(0.0);
    for (var i = 0u; i < u32(clouds.flash_info.x); i++) {
        let to = clouds.flashes[2u * i].xyz - p;
        let d = length(to);
        let step = min(d, 0.24 * clouds.layer.y) / 4.0;
        var tau = 0.0;
        for (var k = 0.5; k < 4.0; k += 1.0) {
            let q = p + to / max(d, 1.0) * (k * step);
            tau += cloud_density(q, cloud_weather(q.xz), 0.0, lod) * step;
        }
        let x = d / (0.11 * clouds.layer.y);
        sum += clouds.flashes[2u * i + 1u].rgb * exp(-0.06 * tau * clouds.layer.z - 0.12 * x) / (1.0 + x * x);
    }
    return sum;
}

fn cloud_light(p: vec3<f32>, dir: vec3<f32>, density: f32, w: CloudWeather, lod: f32) -> vec3<f32> {
    let high = clamp((p.y - clouds.layer.x) / clouds.layer.y, 0.0, 1.0);
    let h = clamp(high / w.tall, 0.0, 1.0);
    // The sky is hidden from the bottom of thick clouds.
    let open = mix(0.22, 1.0, h) * mix(1.0, 0.65, w.rain);
    var light = (clouds.sky.rgb * open + clouds.ground.rgb * (0.45 * (1.0 - h))) * mix(1.0, 0.7, density);
    let sun = mix(clouds.sun_low.rgb, clouds.sun_high.rgb, high);
    if (any(sun > vec3<f32>(0.0))) {
        light += sun * cloud_glow(cloud_depth_to(p, clouds.sun_dir.xyz, lod), dot(dir, clouds.sun_dir.xyz));
    }
    if (any(clouds.moon_light.rgb > vec3<f32>(0.0))) {
        light += clouds.moon_light.rgb * cloud_glow(cloud_depth_to(p, clouds.moon_dir.xyz, lod), dot(dir, clouds.moon_dir.xyz));
    }
    if (clouds.flash_info.x > 0.0) { light += cloud_flash(p, lod); }
    return light;
}

// The thin sheet of ice far above.
fn cloud_ice(dir: vec3<f32>, mu: f32, limit: f32) -> vec4<f32> {
    let none = vec4<f32>(0.0, 0.0, 0.0, 1.0);
    if (clouds.look.w <= 0.0) { return none; }
    let height = clouds.layer.x + 1.25 * clouds.layer.y;
    let t = cloud_cross(mu, height);
    let d = select(t.y, t.x, t.x > 0.0);
    if (d <= 0.0 || d >= limit) { return none; }
    let p = clouds.eye.xz + dir.xz * d;
    let paint = cloud_paint(p);
    let cover = paint.r * cloud_wisps(paint.g);
    if (cover <= 0.004) { return none; }
    let lod = clamp(log2(d / 30000.0), 0.0, 4.0);
    // Streaks along the wind, bent by broader noise.
    let q = (p - clouds.drift.xy * 1.3) * clouds.layer.w;
    let bend = cloud_texel(vec3<f32>(q.x * 0.35, 0.2, q.y * 0.35), lod).rg - 0.5;
    let a = cloud_texel(vec3<f32>(q.x * 0.35 + bend.x * 0.5, 0.45, q.y * 1.7 + bend.y * 0.9), lod);
    let b = cloud_texel(vec3<f32>(q.x * 1.3 + bend.y * 0.6, 0.7, q.y * 5.1 + bend.x * 1.4), lod);
    let streak = 0.62 * a.r + 0.38 * b.r + 0.3 * (b.g - 0.5);
    let depth = 0.55 * paint.b * smoothstep(1.0 - 0.5 * cover, 1.45 - 0.5 * cover, streak + 0.1 * cover) + 0.02 * cover;
    let nu = dot(dir, clouds.sun_dir.xyz);
    var light = clouds.sky.rgb + clouds.sun_high.rgb * (0.25 * (0.7 + mix(cloud_phase(nu, 0.7), cloud_phase(nu, -0.2), 0.5)));
    light += clouds.moon_light.rgb * (0.25 * (0.7 + mix(cloud_phase(dot(dir, clouds.moon_dir.xyz), 0.7), 1.0, 0.5)));
    let fade = 1.0 - smoothstep(0.7, 1.0, d / (3.0 * clouds.look.x));
    let through = exp(-depth * fade / max(abs(mu), 0.25));
    return vec4<f32>(light * (1.0 - through), through);
}

// Rain under the clouds, per metre.
fn cloud_rain(p: vec3<f32>, w: CloudWeather) -> f32 {
    if (w.rain <= 0.004) { return 0.0; }
    // Curtains, drawn out downward and swept back by the wind.
    let below = clouds.layer.x - p.y;
    let q = (p.xz + below * vec2<f32>(0.22, 0.08) - clouds.drift.xy) * clouds.layer.w;
    let n = cloud_texel(vec3<f32>(q.x * 2.1, p.y * clouds.layer.w * 0.12 + 0.3, q.y * 2.1), 1.0);
    return 0.0024 * w.rain * w.rain * smoothstep(0.30, 0.62, dot(n.rgb, vec3<f32>(0.3, 0.35, 0.35))) * mix(0.55, 1.0, clamp(p.y / clouds.layer.x, 0.0, 1.0));
}

// Marches a ray up to limit metres.
fn cloud_march(dir: vec3<f32>, limit: f32, jitter: f32) -> CloudRay {
    var out: CloudRay;
    out.through = 1.0;
    let mu = dir.y;
    let base = clouds.layer.x;
    let roof = base + clouds.layer.y;
    var far = min(limit, clouds.look.x);
    let sea = cloud_cross(mu, 0.0);
    let low = clouds.eye.y < 0.0;
    if (!low && sea.x > 0.0) { far = min(far, sea.x); }
    let ice = cloud_ice(dir, mu, select(far, limit, limit > 1e8 && far == clouds.look.x));

    let lower = cloud_cross(mu, base);
    let upper = cloud_cross(mu, roof);
    var start = 0.0;
    var end = 0.0;
    if (clouds.eye.y < base) {
        start = max(lower.y, 0.0);
        end = max(upper.y, 0.0);
    } else {
        if (clouds.eye.y > roof) { start = select(1e9, upper.x, upper.x > 0.0); }
        end = select(max(upper.y, 0.0), lower.x, lower.x > 0.0);
    }
    end = min(end, far);
    var weight = 0.0;
    var where_at = 0.0;

    // Rain between the camera and the clouds, or below them.
    if (clouds.look.z > 0.0) {
        var a = 0.0;
        var b = far;
        if (clouds.eye.y < base) {
            b = min(far, select(far, lower.y, lower.y > 0.0));
        } else {
            a = select(far, lower.x, lower.x > 0.0);
        }
        a = min(a, b);
        let steps = 14.0;
        for (var i = 0.0; i < steps && b > a; i += 1.0) {
            let f0 = i / steps;
            let f1 = (i + 1.0) / steps;
            let f = (i + jitter) / steps;
            let d = a + (b - a) * f * f;
            let size = (b - a) * (f1 * f1 - f0 * f0);
            let p = vec3<f32>(clouds.eye.x + dir.x * d, cloud_height(mu, d), clouds.eye.z + dir.z * d);
            let w = cloud_weather(p.xz);
            let rain = cloud_rain(p, w);
            if (rain > 0.0) {
                let step = 1.0 - exp(-rain * size);
                let nu = dot(dir, clouds.sun_dir.xyz);
                let light = 0.32 * clouds.sky.rgb + 0.15 * clouds.ground.rgb
                    + clouds.sun_low.rgb * (0.25 * mix(0.25, 1.0, 1.0 - w.cover) * cloud_phase(nu, 0.6))
                    + clouds.moon_light.rgb * 0.08;
                out.light += out.through * step * light;
                weight += out.through * step;
                where_at += out.through * step * d;
                out.through *= 1.0 - step;
            }
        }
    }

    if (end > start) {
        let most = clouds.sun_high.w;
        var t = start;
        var coarse = true;
        var first = jitter;
        for (var i = 0.0; i < most && t < end && out.through > 0.01; i += 1.0) {
            // Steps grow with distance, as what they show gets smaller.
            let fine = max(0.007 * clouds.layer.y + 0.016 * t, (end - start) / (most * 2.2));
            let size = select(fine, 3.0 * fine, coarse);
            let d = t + first * size;
            first = jitter;
            if (d >= end) { break; }
            let p = vec3<f32>(clouds.eye.x + dir.x * d, cloud_height(mu, d), clouds.eye.z + dir.z * d);
            let w = cloud_weather(p.xz);
            // The width of a pixel. Noise covers what lies between two steps.
            let lod = clamp(log2(clouds.ground.w * d * clouds.layer.w * 128.0), 0.0, 4.0);
            if (coarse) {
                if (cloud_density(p, w, 0.0, lod) > 0.0) {
                    coarse = false; // look at this stretch again, closer
                } else {
                    t += size;
                }
                continue;
            }
            let density = cloud_density(p, w, 1.0 - smoothstep(24.0, 80.0, clouds.ground.w * d), lod) * (1.0 - smoothstep(0.7, 1.0, d / clouds.look.x));
            if (density > 0.0) {
                let step = 1.0 - exp(-density * clouds.layer.z * (1.0 + 0.8 * w.rain) * size);
                out.light += out.through * step * cloud_light(p, dir, density, w, lod);
                weight += out.through * step;
                where_at += out.through * step * d;
                out.through *= 1.0 - step;
            } else if (cloud_density(p, w, 0.0, lod) <= 0.0) {
                coarse = true;
            }
            t += size;
        }
        // What is left would hardly show, and stops the sun's disc.
        if (out.through <= 0.01) { out.through = 0.0; }
    }
    out.distance = select(start, where_at / max(weight, 1e-6), weight > 1e-4);
    if (clouds.eye.y < roof) {
        out.light += out.through * ice.rgb;
    } else {
        out.light = ice.rgb + ice.a * out.light;
    }
    out.through *= ice.a;
    return out;
}
