// Light of the 2D scene. Positions are the view's pixels, y down, and z
// towards the viewer, so a 2D scene is lit as a relief seen from above.
struct Light2D {
    position: vec4<f32>, // xyz, w range
    color: vec4<f32>,    // rgb, intensity and distance scale included; w the least squared distance
};

struct Lighting2D {
    ambient: vec4<f32>,   // rgb, w length of light tree
    sun: vec4<f32>,       // xyz towards the sun, w length of box tree
    sun_color: vec4<f32>,
    grade: vec4<f32>,
    records: array<Light2D>,
};

@group(0) @binding(0) var<storage, read> lighting: Lighting2D;

// A bounding record covers all descendants. Skip a disjoint subtree
// with one jump or advance to its first child.
fn l2_step(node: Light2D, lo: vec2<f32>, hi: vec2<f32>) -> u32 {
    let outside = any(node.position.xy > hi) || any(node.color.xy < lo);
    return select(1u,u32(-node.position.w),outside);
}

// l2_reaches is whether the segment from p along d (its whole length) passes
// every box.
fn l2_reaches(p: vec3<f32>, d: vec3<f32>) -> bool {
    let step = select(d, vec3<f32>(1e-4), abs(d) < vec3<f32>(1e-4));
    // The ray parameter is a fraction of d. Keep the tolerance in pixels.
    let eps = 1e-3 / max(length(d), 1e-3);
    let ray_lo = min(p.xy,p.xy+d.xy);
    let ray_hi = max(p.xy,p.xy+d.xy);
    for (var i = 0u; i < u32(lighting.sun.w); ) {
        let node = lighting.records[u32(lighting.ambient.w)+i];
        if node.position.w < 0.0 {
            i += l2_step(node,ray_lo,ray_hi);
            continue;
        }
        i++;
        let a = (node.position.xyz - p) / step;
        let b = (node.color.xyz - p) / step;
        let lo = min(a, b);
        let hi = max(a, b);
        let enter = max(max(lo.x, lo.y), lo.z);
        let leave = min(min(hi.x, hi.y), hi.z);
        // Starting on a box's top is outside it.
        if (leave > max(enter, 0.0) + eps && enter < 1.0 - eps) { return false; }
    }
    for(var i=0u;i<u32(lighting.sun_color.w);){
        let record=lighting.records[u32(lighting.ambient.w)+u32(lighting.sun.w)+i];
        if record.position.w < 0.0 {
            i += l2_step(record,ray_lo,ray_hi);
            continue;
        }
        i++;
        let start=record.position;
        let edge=record.color.xy;
        let det=d.x*edge.y-d.y*edge.x;
        if abs(det)<1e-6 {continue;}
        let delta=start.xy-p.xy;
        let t=(delta.x*edge.y-delta.y*edge.x)/det;
        let u=(delta.x*d.y-delta.y*d.x)/det;
        if t>eps && t<1.0-eps && u>=0.0 && u<=1.0 && p.z+t*d.z<start.z {return false;}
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
    for (var i = 0u; i < u32(lighting.ambient.w); ) {
        let lamp = lighting.records[i];
        let at = lamp.position;
        if at.w < 0.0 {
            i += l2_step(lamp,p.xy,p.xy);
            continue;
        }
        i++;
        let d = at.xyz - p;
        let dist2 = dot(d, d);
        let f = dist2 / (at.w * at.w);
        if (f >= 1.0) { continue; }
        let dir = d * inverseSqrt(max(dist2, 1e-6));
        let facing = mix(max(dot(n, dir), 0.0), 0.5, scatter);
        if (facing <= 0.0 || !l2_reaches(p, d)) { continue; }
        let window = 1.0 - f * f;
        let power = facing * window * window / max(dist2, lamp.color.w);
        let peak = max(lamp.color.r, max(lamp.color.g, lamp.color.b));
        sum = sum + vec4<f32>(lamp.color.rgb * power, l2_gloss(n, dir) * shine * power * peak);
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
