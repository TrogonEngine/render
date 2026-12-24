// The sparkles of single flakes in a highlight, after Deliot and Belcour,
// "Real-Time Rendering of Glinty Appearances using Distributed Binomial
// Laws on Anisotropic Grids", High-Performance Graphics 2023. Written from
// the paper.
//
// A pixel covers many flakes, or a part of one. How many of them mirror the
// light into the eye follows a binomial law, whose mean is what the smooth
// GGX lobe says. The count must stay the same while the surface moves
// under the pixels, so it belongs to cells of grids on the surface: a pixel
// blends the grids whose cells fit its footprint in size, stretch and
// direction. Only shaders whose surface graph has glints include this file.

const GLINT_CELLS: u32 = 12u;
const GLINT_TURNS: f32 = 16.0; // directions of the stretched cells in half a turn

struct GlintField {
    frame: mat3x3<f32>,
    seeds: array<u32, 12>,
    flakes: array<f32, 12>, // in each cell, by its weight in this pixel
    total: f32,
    amount: f32,
};
var<private> glints: GlintField;

// One step of a PCG permutation (Jarzynski and Olano 2020).
fn glint_hash(x: u32) -> u32 {
    let s = x * 747796405u + 2891336453u;
    let w = ((s >> ((s >> 28u) + 4u)) ^ s) * 277803737u;
    return (w >> 22u) ^ w;
}

fn glint_random(x: u32) -> f32 { return f32(x >> 8u) * (1.0 / 16777216.0); }

// The three corners of the triangle of a regular lattice around p, and
// their weights.
struct GlintTriangle {
    cells: array<vec2<i32>, 3>,
    weights: vec3<f32>,
};

fn glint_triangle(p: vec2<f32>) -> GlintTriangle {
    let q = vec2<f32>(p.x - p.y * 0.57735027, p.y * 1.15470054);
    let cell = vec2<i32>(floor(q));
    let f = fract(q);
    var out: GlintTriangle;
    out.cells[1] = cell + vec2<i32>(1, 0);
    out.cells[2] = cell + vec2<i32>(0, 1);
    if (f.x + f.y < 1.0) {
        out.cells[0] = cell;
        out.weights = vec3<f32>(1.0 - f.x - f.y, f.x, f.y);
    } else {
        out.cells[0] = cell + vec2<i32>(1, 1);
        out.weights = vec3<f32>(f.x + f.y - 1.0, 1.0 - f.y, 1.0 - f.x);
    }
    return out;
}

// glints_setup finds the cells under a pixel. dx and dy are how far the
// surface coordinates move from it to its neighbours.
fn glints_setup(uv: vec2<f32>, dx: vec2<f32>, dy: vec2<f32>, frame_of: mat3x3<f32>) {
    glints.frame = frame_of;
    // The footprint is an ellipse whose axes are the singular values of
    // (dx, dy).
    let xx = dx.x * dx.x + dy.x * dy.x;
    let yy = dx.y * dx.y + dy.y * dy.y;
    let xy = dx.x * dx.y + dy.x * dy.y;
    let middle = 0.5 * (xx + yy);
    let spread = length(vec2<f32>(0.5 * (xx - yy), xy));
    // Up close a cell is one flake, which does not get smaller.
    let minor = max(sqrt(max(middle - spread, 0.0)), GLINT_SIZE);
    let major = clamp(sqrt(middle + spread), minor, minor * 8.0);
    let turn = atan2(xy, 0.5 * (xx - yy)) * (0.5 / PI) * GLINT_TURNS;
    glints.total = GLINT_DENSITY * minor * major;
    // Round cells have no direction. Blend towards them, so that the angle
    // of a round footprint, which is noise, does not matter.
    let at = vec3<f32>(log2(minor), log2(major / minor), turn);
    let low = floor(at);
    let f = at - low;
    // The four grids at the corners of a tetrahedron of the unit cube.
    let top = dot(f, choose_axis(f, true));
    let bottom = dot(f, choose_axis(f, false));
    let mid = f.x + f.y + f.z - top - bottom;
    let weights = vec4<f32>(1.0 - top, top - mid, mid - bottom, bottom);
    for (var g = 0u; g < 4u; g++) {
        var corner = low;
        if (g == 1u) { corner += choose_axis(f, true); }
        if (g == 2u) { corner += vec3<f32>(1.0) - choose_axis(f, false); }
        if (g == 3u) { corner += vec3<f32>(1.0); }
        let round = corner.y < 0.5;
        // Turns a whole half circle apart are the same grid.
        let step = select(corner.z - GLINT_TURNS * floor(corner.z / GLINT_TURNS), 0.0, round);
        let angle = step * (PI / GLINT_TURNS);
        let axis = vec2<f32>(cos(angle), sin(angle));
        let small = exp2(corner.x);
        let id = glint_hash(u32(i32(corner.x) + 64) + (u32(corner.y) << 8u) + (u32(step) << 16u));
        let shift = vec2<f32>(glint_random(id), glint_random(glint_hash(id)));
        let p = vec2<f32>(dot(uv, axis) / (small * exp2(corner.y)), dot(uv, vec2<f32>(-axis.y, axis.x)) / small) + shift;
        let t = glint_triangle(p);
        for (var c = 0u; c < 3u; c++) {
            glints.seeds[g * 3u + c] = glint_hash(bitcast<u32>(t.cells[c].x) + glint_hash(bitcast<u32>(t.cells[c].y) + id));
            glints.flakes[g * 3u + c] = glints.total * weights[g] * t.weights[c];
        }
    }
}

// The axis of the greatest or the least of three numbers.
fn choose_axis(f: vec3<f32>, greatest: bool) -> vec3<f32> {
    if (greatest) {
        if (f.x >= f.y && f.x >= f.z) { return vec3<f32>(1.0, 0.0, 0.0); }
        if (f.y >= f.z) { return vec3<f32>(0.0, 1.0, 0.0); }
        return vec3<f32>(0.0, 0.0, 1.0);
    }
    if (f.z < f.x && f.z <= f.y) { return vec3<f32>(0.0, 0.0, 1.0); }
    if (f.y < f.x) { return vec3<f32>(0.0, 1.0, 0.0); }
    return select(vec3<f32>(1.0, 0.0, 0.0), vec3<f32>(0.0, 0.0, 1.0), f.z < f.x);
}

// glint_lobe replaces the value d of the smooth lobe at the half vector h
// by the share of flakes that really face it, tinted.
fn glint_lobe(h: vec3<f32>, d: f32) -> vec3<f32> {
    // A flake mirrors the light if its normal lies in a small disc around
    // h. By the definition of d, that is this share of them.
    let disc = PI * GLINT_SPREAD * GLINT_SPREAD;
    let p = min(d * disc, 1.0);
    let mean = glints.total * p;
    // Many flakes make the smooth lobe. Few enough make nothing.
    if (glints.amount <= 0.0 || mean > 400.0 || mean < 1e-5) { return vec3<f32>(d); }
    let miss = log(max(1.0 - p, 1e-6));
    let slope = vec2<f32>(dot(h, glints.frame[0]), dot(h, glints.frame[1])) / sqrt(disc);
    var sum = vec3<f32>(0.0);
    for (var i = 0u; i < GLINT_CELLS; i++) {
        let flakes = glints.flakes[i];
        if (flakes <= 0.0) { continue; }
        // Each cell has flakes of its own, so other half vectors light
        // them up: turn and move the grid of half vectors.
        let seed = glints.seeds[i];
        let angle = 6.2831853 * glint_random(seed);
        let axis = vec2<f32>(cos(angle), sin(angle));
        let t = glint_triangle(vec2<f32>(dot(slope, axis), axis.x * slope.y - axis.y * slope.x) + vec2<f32>(f32(seed & 63u), f32((seed >> 6u) & 63u)) + glint_random(glint_hash(seed)));
        for (var c = 0u; c < 3u; c++) {
            let n = flakes * t.weights[c];
            let r = glint_hash(bitcast<u32>(t.cells[c].x) + glint_hash(bitcast<u32>(t.cells[c].y) + seed));
            // The chance that any flake is lit. The ramp lets a flake come
            // and go smoothly as its cell's weight changes.
            let any_lit = 1.0 - exp(n * miss);
            let ramp = 0.35 * (1.0 - any_lit);
            let on = clamp((any_lit - glint_random(r)) / max(any_lit * ramp, 1e-9), 0.0, 1.0) / (1.0 - 0.5 * ramp);
            if (on <= 0.0) { continue; }
            // Then the count around its mean, uniform with the variance of
            // the binomial as far as it stays positive.
            let count = n * p / any_lit;
            let more = count - min(count, 1.0);
            let wide = min(1.0, sqrt(3.0 * max(more * (1.0 - p), 0.0)) / max(more, 1e-6));
            let other = glint_hash(r);
            let lit = on * (min(count, 1.0) + more * (1.0 + wide * (2.0 * glint_random(other) - 1.0)));
            let hue = vec3<f32>(1.0) + cos(6.2831853 * (glint_random(glint_hash(other)) + vec3<f32>(0.0, 0.33333, 0.66667)));
            sum += lit * mix(vec3<f32>(1.0), hue, GLINT_COLOUR);
        }
    }
    let sparkle = sum * (d / mean);
    let smooth_part = max(smoothstep(100.0, 400.0, mean), 1.0 - glints.amount);
    return mix(sparkle, vec3<f32>(d), smooth_part);
}
