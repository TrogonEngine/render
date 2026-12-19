// Light of the 2D scene. Positions are the view's pixels, y down, and z
// towards the viewer, so a 2D scene is lit as a relief seen from above.
struct Light2D {
    position: vec4<f32>, // xyz, w range
    color: vec4<f32>,    // rgb, intensity and distance scale included; w the least squared distance
};

struct Lighting2D {
    ambient: vec4<f32>,   // rgb, w number of lights
    sun: vec4<f32>,       // xyz towards the sun, w number of boxes
    sun_color: vec4<f32>,
    lights: array<Light2D, 16>,
    box_min: array<vec4<f32>, 16>, // sprites that cast shadows
    box_max: array<vec4<f32>, 16>,
};

@group(0) @binding(0) var<uniform> lighting: Lighting2D;

// l2_reaches is whether the segment from p along d (its whole length) passes
// every box.
fn l2_reaches(p: vec3<f32>, d: vec3<f32>) -> bool {
    let step = select(d, vec3<f32>(1e-4), abs(d) < vec3<f32>(1e-4));
    // The ray parameter is a fraction of d. Keep the tolerance in pixels.
    let eps = 1e-3 / max(length(d), 1e-3);
    for (var i = 0u; i < u32(lighting.sun.w); i = i + 1u) {
        let a = (lighting.box_min[i].xyz - p) / step;
        let b = (lighting.box_max[i].xyz - p) / step;
        let lo = min(a, b);
        let hi = max(a, b);
        let enter = max(max(lo.x, lo.y), lo.z);
        let leave = min(min(hi.x, hi.y), hi.z);
        // Starting on a box's top is outside it.
        if (leave > max(enter, 0.0) + eps && enter < 1.0 - eps) { return false; }
    }
    return true;
}

// l2_lit is the light a white surface at p with normal n sends to the viewer.
// scatter is how much passes through; shine adds highlights in w.
fn l2_lit(p: vec3<f32>, n: vec3<f32>, scatter: f32, shine: f32) -> vec4<f32> {
    var sum = vec4<f32>(lighting.ambient.rgb, 0.0);
    let sun = mix(max(dot(n, lighting.sun.xyz), 0.0), 0.5, scatter);
    if (sun > 0.0 && dot(lighting.sun_color.rgb, vec3<f32>(1.0)) > 0.0 && l2_reaches(p, lighting.sun.xyz * 10000.0)) {
        sum = sum + vec4<f32>(lighting.sun_color.rgb * sun, l2_gloss(n, lighting.sun.xyz) * shine * sun);
    }
    for (var i = 0u; i < u32(lighting.ambient.w); i = i + 1u) {
        let at = lighting.lights[i].position;
        let d = at.xyz - p;
        let dist2 = dot(d, d);
        let f = dist2 / (at.w * at.w);
        if (f >= 1.0) { continue; }
        let dir = d * inverseSqrt(max(dist2, 1e-6));
        let facing = mix(max(dot(n, dir), 0.0), 0.5, scatter);
        if (facing <= 0.0 || !l2_reaches(p, d)) { continue; }
        let window = 1.0 - f * f;
        let power = facing * window * window / max(dist2, lighting.lights[i].color.w);
        let peak = max(lighting.lights[i].color.r, max(lighting.lights[i].color.g, lighting.lights[i].color.b));
        sum = sum + vec4<f32>(lighting.lights[i].color.rgb * power, l2_gloss(n, dir) * shine * power * peak);
    }
    return sum;
}

fn l2_gloss(n: vec3<f32>, l: vec3<f32>) -> f32 {
    return pow(max(dot(n, normalize(l + vec3<f32>(0.0, 0.0, 1.0))), 0.0), 48.0) * 2.0;
}

fn l2_linear(c: vec3<f32>) -> vec3<f32> {
    let lo = c / 12.92;
    let hi = pow((c + vec3<f32>(0.055)) / 1.055, vec3<f32>(2.4));
    return select(hi, lo, c <= vec3<f32>(0.04045));
}

// l2_shown encodes linear light for the output. Up to 0.8 it is exact; above,
// it bends towards white instead of clipping.
fn l2_shown(c: vec3<f32>) -> vec3<f32> {
    let over = vec3<f32>(0.8) + 0.2 * (vec3<f32>(1.0) - exp((vec3<f32>(0.8) - c) * 5.0));
    let m = select(over, c, c <= vec3<f32>(0.8));
#ifdef LINEAR_OUT
    return m;
#else
    let hi = 1.055 * pow(max(m, vec3<f32>(0.0)), vec3<f32>(1.0 / 2.4)) - 0.055;
    return select(hi, m * 12.92, m <= vec3<f32>(0.0031308));
#endif
}
