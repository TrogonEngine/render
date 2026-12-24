// Reads the volumes. Includers bind plumes and plume_pool.
#include "plume_data.wgsl"

fn plume_cells(i: u32, p: vec3<f32>) -> vec3<f32> {
    let q = vec4<f32>(p, 1.0);
    return vec3<f32>(dot(plumes.items[i].from_packet[0], q), dot(plumes.items[i].from_packet[1], q), dot(plumes.items[i].from_packet[2], q));
}

fn plume_turned(i: u32, d: vec3<f32>) -> vec3<f32> {
    return vec3<f32>(dot(plumes.items[i].from_packet[0].xyz, d), dot(plumes.items[i].from_packet[1].xyz, d), dot(plumes.items[i].from_packet[2].xyz, d));
}

fn plume_place(i: u32, c: vec3<f32>) -> vec3<f32> {
    let q = vec4<f32>(c, 1.0);
    return vec3<f32>(dot(plumes.items[i].to_packet[0], q), dot(plumes.items[i].to_packet[1], q), dot(plumes.items[i].to_packet[2], q));
}

// Where a ray enters and leaves a volume's box, in packet units along it.
fn plume_span(i: u32, origin: vec3<f32>, dir: vec3<f32>) -> vec2<f32> {
    let o = plume_cells(i, origin);
    let d = plume_turned(i, dir);
    let inv = 1.0 / select(d, vec3<f32>(1e-7), abs(d) < vec3<f32>(1e-7));
    let a = -o * inv;
    let b = (plumes.items[i].lattice.xyz - o) * inv;
    let lo = min(a, b);
    let hi = max(a, b);
    return vec2<f32>(max(lo.x, max(lo.y, lo.z)), min(hi.x, min(hi.y, hi.z)));
}

struct PlumePoint {
    value: vec3<f32>,  // density, temperature, emission: 1 for the highest code
    brick: vec3<f32>,  // the corner of the brick, in cells
    empty: bool,       // the whole brick
};

// c is in cells and inside the box.
fn plume_at(i: u32, c: vec3<f32>) -> PlumePoint {
    let place = plumes.items[i].place;
    let grid = plumes.items[i].bricks;
    let b = min(vec3<u32>(max(c, vec3<f32>(0.0))) / 8u, grid.xyz - vec3<u32>(1u));
    var out: PlumePoint;
    out.brick = vec3<f32>(b * 8u);
    let slot = plume_pool[place.x + b.x + grid.x * (b.y + grid.y * b.z)];
    out.empty = slot == 0u;
    if (out.empty) { return out; }
    var n = 9u;
    var first = place.y + (slot - 1u) * 729u;
    var local = c - out.brick;
    if (grid.w > 0u) {
        n = grid.w;
        first = place.y;
        local = c;
    }
    local = clamp(local, vec3<f32>(0.0), vec3<f32>(f32(n - 1u)));
    let base = min(vec3<u32>(local), vec3<u32>(n - 2u));
    let f = local - vec3<f32>(base);
    first += base.x + n * (base.y + n * base.z);
    for (var k = 0u; k < 8u; k++) {
        let corner = vec3<u32>(k & 1u, (k >> 1u) & 1u, k >> 2u);
        let w = select(1.0 - f, f, corner == vec3<u32>(1u));
        let v = plume_pool[first + corner.x + n * (corner.y + n * corner.z)];
        out.value += w.x * w.y * w.z * vec3<f32>(f32(v & 0xffffu) / 65535.0, f32((v >> 16u) & 0xffu) / 255.0, f32(v >> 24u) / 255.0);
    }
    return out;
}

fn plume_extinction(i: u32, value: vec3<f32>) -> f32 {
    return plumes.items[i].range.x * value.x + plumes.items[i].range.z * value.y * value.y;
}

// What a metre gives off. Soot glows like a black body, whose colour comes
// from Planck's law at 610, 550 and 465 nm. Its brightness follows the fourth
// power of the heat: the eye adapts to fire more than these bands would show.
fn plume_glow(i: u32, value: vec3<f32>) -> vec3<f32> {
    var out = plumes.items[i].emission.rgb * value.z;
    let kelvin = plumes.items[i].range.y * value.y;
    if (kelvin > 650.0 && plumes.items[i].emission.w > 0.0) {
        let t = min(kelvin, 6000.0);
        let hue = vec3<f32>(1.0, 1.68 * exp(-2573.0 / t), 3.88 * exp(-7355.0 / t));
        let r = kelvin / 1500.0;
        out += hue * (plumes.items[i].emission.w * smoothstep(650.0, 950.0, kelvin) * r * r * r * r);
    }
    return out;
}

// The optical depth that all volumes put along a ray.
fn plume_depth(origin: vec3<f32>, dir: vec3<f32>, most: f32, steps: f32, jitter: f32) -> f32 {
    var depth = 0.0;
    for (var i = 0u; i < plumes.count.x; i++) {
        var span = plume_span(i, origin, dir);
        span = vec2<f32>(max(span.x, 0.0), min(span.y, most));
        let len = span.y - span.x;
        if (len <= 0.0) { continue; }
        let stride = max(len / steps, plumes.items[i].lattice.w);
        var sum = 0.0;
        for (var t = span.x + jitter * stride; t < span.y; t += stride) {
            sum += plume_extinction(i, plume_at(i, plume_cells(i, origin + dir * t)).value);
            if (depth + sum * stride > 7.0) { break; }
        }
        depth += sum * stride;
        if (depth > 7.0) { return depth; }
    }
    return depth;
}
