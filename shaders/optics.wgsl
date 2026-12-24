// Rainbows and ice halos (gfx.SkyOptics). optics_table.go traces the light
// through drops and crystals. What is here finds the drops: rain that the
// sun shines on, or ice high up. Both scatter light once.
#include "optics_pass.wgsl"

fn optics_paint(at: vec2<f32>) -> vec4<f32> {
    let uv = (at - optics.place.xy) * optics.place.zw;
    if (optics.map.x > 0.0) { return textureSampleLevel(optics_map, optics_tile, uv, 0.0); }
    let t = textureSampleLevel(optics_map, optics_clamp, uv, 0.0);
    return select(vec4<f32>(0.0), t, all(uv >= vec2<f32>(0.0)) && all(uv <= vec2<f32>(1.0)));
}

// How much of a light the table's row sends out at an angle.
fn optics_spread(row: i32, angle: f32) -> vec3<f32> {
    let x = angle / 1.1170107 * 512.0 - 0.5;
    let i = i32(floor(x));
    if (i >= 511) { return vec3<f32>(0.0); }
    let a = textureLoad(optics_table, vec2<i32>(max(i, 0), row), 0).rgb;
    let b = textureLoad(optics_table, vec2<i32>(i + 1, row), 0).rgb;
    return mix(a, b, fract(x)) * (1.0 - smoothstep(1.0, 1.1, angle));
}

// The share of a light that the clouds let through to a point below them.
fn optics_lit(p: vec3<f32>, toward: vec3<f32>) -> vec2<f32> {
    let at = p.xz + toward.xz / max(toward.y, 0.06) * max(optics.eye.w - p.y, 0.0);
    let q = (at - optics.shade.xy) / optics.shade.z;
    return textureSampleLevel(optics_shade, optics_clamp, q / (1.0 + abs(q)) * 0.5 + 0.5, 0.0).ba;
}

fn rainbow(dir: vec3<f32>, limit: f32) -> vec3<f32> {
    let sun = optics_spread(0, acos(clamp(-dot(dir, optics.sun_dir.xyz), -1.0, 1.0))) * optics.sun_light.rgb;
    let moon = optics_spread(0, acos(clamp(-dot(dir, optics.moon_dir.xyz), -1.0, 1.0))) * optics.moon_light.rgb;
    if (all(sun + moon <= vec3<f32>(0.0))) { return vec3<f32>(0.0); }
    var far = min(limit, 9000.0);
    if (dir.y < 0.0 && optics.eye.y > 0.0) { far = min(far, optics.eye.y / -dir.y); }
    if (optics.eye.w > 0.0) {
        if (optics.eye.y >= optics.eye.w) { return vec3<f32>(0.0); }
        if (dir.y > 0.0) { far = min(far, (optics.eye.w - optics.eye.y) / dir.y); }
    }
    var through = 1.0;
    var seen = vec2<f32>(0.0);
    for (var i = 0.0; i < 16.0; i += 1.0) {
        let f = (i + 0.5) / 16.0;
        let p = optics.eye.xyz + dir * (far * f * f);
        var rain = optics.look.z * exp(-far * f * f / 2500.0);
        var lit = vec2<f32>(1.0);
        if (optics.eye.w > 0.0) {
            if (optics.map.y > 0.0) {
                let t = optics_paint(p.xz);
                rain += 0.0024 * t.a * t.a * step(0.004, t.r);
            }
            if (rain > 0.0) { lit = vec2<f32>(optics_lit(p, optics.sun_dir.xyz).x, optics_lit(p, optics.moon_dir.xyz).y); }
        }
        let part = 1.0 - exp(-rain * far * (2.0 * f / 16.0));
        seen += through * part * lit;
        through *= 1.0 - part;
    }
    return (sun * seen.x + moon * seen.y) * optics.look.x;
}

fn sun_dogs(dir: vec3<f32>, toward: vec3<f32>, row: i32) -> vec3<f32> {
    let flat_dir = max(length(dir.xz), 1e-3);
    let flat_sun = max(length(toward.xz), 1e-3);
    let around = acos(clamp(dot(dir.xz, toward.xz) / (flat_dir * flat_sun), -1.0, 1.0));
    // The crystals float level but for a degree or two.
    let off = (asin(clamp(dir.y, -1.0, 1.0)) - asin(clamp(toward.y, -1.0, 1.0))) / 0.021;
    return optics_spread(row, around) * (exp(-0.5 * off * off) / flat_sun);
}

fn halo(dir: vec3<f32>) -> vec3<f32> {
    if (dir.y <= 0.0) { return vec3<f32>(0.0); }
    var ice = optics.look.w;
    if (optics.map.z > 0.0 && optics.eye.y < optics.map.w) {
        let t = optics_paint(optics.eye.xz + dir.xz * ((optics.map.w - optics.eye.y) / max(dir.y, 0.02)));
        ice += 0.35 * t.r * smoothstep(0.72, 0.95, t.g) * mix(0.4, 1.0, t.b);
    }
    if (ice <= 0.0) { return vec3<f32>(0.0); }
    let part = (1.0 - exp(-ice / max(dir.y, 0.25))) * smoothstep(0.0, 0.08, dir.y);
    var light = vec3<f32>(0.0);
    if (any(optics.sun_light.rgb > vec3<f32>(0.0))) {
        let ring = optics_spread(1, acos(clamp(dot(dir, optics.sun_dir.xyz), -1.0, 1.0)));
        light += (ring + optics.sun_dir.w * sun_dogs(dir, optics.sun_dir.xyz, 2)) * optics.sun_light.rgb;
    }
    if (any(optics.moon_light.rgb > vec3<f32>(0.0))) {
        let ring = optics_spread(1, acos(clamp(dot(dir, optics.moon_dir.xyz), -1.0, 1.0)));
        light += (ring + optics.moon_dir.w * sun_dogs(dir, optics.moon_dir.xyz, 3)) * optics.moon_light.rgb;
    }
    return light * (part * optics.look.y);
}
