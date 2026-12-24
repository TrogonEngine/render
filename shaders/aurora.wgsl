// Aurora curtains (gfx.Aurora). As in O. Lawlor and J. Genetti,
// "Interactive Volume Rendering Aurora on the GPU", WSCG 2011, a curtain is
// a line in plan drawn out along the magnetic field, with colours by height.
// But the light where a ray crosses it is worked out in closed form, so
// that few steps give sharp folds without noise.
#include "aurora_pass.wgsl"

const AURORA_STEPS = 28.0;
const AURORA_PARTS = 5.0; // of the steps that meet a curtain

// How far along a ray over the round planet a height is, in kilometres.
fn aurora_reach(mu: f32, height: f32) -> f32 {
    let b = 6371.0 * mu;
    return 2.0 * height * 6371.0 / (b + sqrt(b * b + 2.0 * 6371.0 * height));
}

fn aurora_row(x: f32, row: f32) -> vec4<f32> {
    let q = x / 400.0;
    return textureSampleLevel(aurora_shape, aurora_clamp, vec2<f32>(q / (1.0 + abs(q)) * 0.5 + 0.5, (row + 0.5) / 4.0), 0.0);
}

// Colour by the height over the lower edge. Strong rays reach higher.
fn aurora_glow(above: f32, bright: f32, ray: f32) -> vec3<f32> {
    let body = smoothstep(-4.0, 5.0, above) * exp(-max(above, 0.0) / (13.0 + 30.0 * ray));
    let crown = smoothstep(25.0, 120.0, above) * exp(-max(above - 25.0, 0.0) / 75.0);
    let low = (above + 0.5) / 4.5;
    return aurora.color.rgb * (body * (0.55 + 0.7 * ray)) + aurora.crown.rgb * (0.3 * crown * (0.6 + 0.6 * ray))
        + aurora.fringe.rgb * (exp(-low * low) * 0.55 * bright * bright * ray);
}

struct AuroraStep {
    s: f32,       // kilometres along the ray
    h: f32,       // height
    g: vec4<f32>, // how far poleward of each curtain
};

fn aurora_at(mu: f32, pole: f32, along: f32, h: f32) -> AuroraStep {
    let s = aurora_reach(mu, h);
    // The field leans away from the pole on its way up.
    return AuroraStep(s, h, vec4<f32>(pole * s + 0.2 * (h - 100.0)) - aurora.place - aurora_row(along * s, 0.0));
}

// The light of each curtain over a stretch of the ray. A curtain glows by
// w^3 / (w^2 + g^2)^1.5 at a distance g, which has this mean.
fn aurora_stretch(a: AuroraStep, b: AuroraStep) -> vec4<f32> {
    let w = 1.5 + 0.0015 * b.s;
    let ra = sqrt(w * w + a.g * a.g);
    let rb = sqrt(w * w + b.g * b.g);
    let change = b.g - a.g;
    let still = abs(change) < vec4<f32>(0.02 * w);
    let mean = select((b.g / rb - a.g / ra) / select(change, vec4<f32>(1.0), still) * w, w * w * w / (rb * rb * rb), still);
    return mean * ((b.s - a.s) / 3.0);
}

fn aurora_light(dir: vec3<f32>) -> vec3<f32> {
    if (dir.y <= 0.0) { return vec3<f32>(0.0); }
    let pole = dot(dir.xz, aurora.pole.xy);
    let along = dot(dir.xz, vec2<f32>(-aurora.pole.y, aurora.pole.x));
    var sum = vec3<f32>(0.0);
    var last = aurora_at(dir.y, pole, along, 86.0);
    for (var j = 1.0; j <= AURORA_STEPS; j += 1.0) {
        let f = j / AURORA_STEPS;
        let next = aurora_at(dir.y, pole, along, 86.0 + 254.0 * f * sqrt(f));
        if (any(aurora_stretch(last, next) * aurora.weight > vec4<f32>(0.006))) {
            // The curtains bend within the step. Without a closer look
            // their rays would zigzag from step to step.
            var a = last;
            for (var k = 1.0; k <= AURORA_PARTS; k += 1.0) {
                var b = aurora_at(dir.y, pole, along, mix(last.h, next.h, k / AURORA_PARTS));
                var light = aurora_stretch(a, b) * aurora.weight;
                for (var i = 0; i < 4; i++) {
                    if (light[i] < 0.003) { continue; }
                    // Where in the step it is crossed.
                    let change = b.g[i] - a.g[i];
                    let at = clamp(-a.g[i] / select(change, 1.0, abs(change) < 1e-3), 0.0, 1.0);
                    let x = along * mix(a.s, b.s, at);
                    // Variables, as DXIL and others can only index those.
                    var glow = aurora_row(x, 1.0);
                    var rays = aurora_row(x, 2.0);
                    var lift = aurora_row(x, 3.0);
                    let bright = glow[i];
                    let edge = 100.0 + lift[i];
                    sum += aurora_glow(mix(a.h, b.h, at) - edge, bright, rays[i]) * (light[i] * bright);
                }
                a = b;
            }
        }
        last = next;
    }
    // Looking along a curtain is brighter, but not without end.
    sum = sum / (1.0 + 0.16 * max(sum.r, max(sum.g, sum.b)));
    // The air near the horizon takes the most of it.
    let air = exp(-vec3<f32>(0.05, 0.10, 0.2) / (dir.y + 0.03));
    return sum * air * (aurora.pole.z * smoothstep(0.0, 0.03, dir.y));
}
