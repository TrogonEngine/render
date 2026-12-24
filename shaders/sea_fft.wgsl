// The sea at one time. Rows and columns of each cascade are transformed by a
// Stockham radix-4 FFT of 256 points in workgroup memory (Govindaraju et al.
// 2008, High Performance Discrete Fourier Transforms on Graphics Processors).
// The fields are those of Tessendorf 2001, Simulating Ocean Water. All are
// real, so one complex transform carries two.
#include "sea_compute.wgsl"

const SEA_TAU: f32 = 6.28318530718;

var<workgroup> sea_line_a: array<vec4<f32>, 256>;
var<workgroup> sea_line_b: array<vec4<f32>, 256>;

struct SeaCell {
    a: vec4<f32>, // height + i sideways x, sideways z + i d(sideways x)/dz
    b: vec4<f32>, // slope x + i slope z, d(sideways x)/dx + i d(sideways z)/dz
};

fn sea_turn(v: vec4<f32>, w: vec2<f32>) -> vec4<f32> {
    return v * w.x + vec4<f32>(-v.y, v.x, -v.w, v.z) * w.y;
}

fn sea_mode(cascade: u32, x: u32, z: u32) -> SeaCell {
    let first = cascade * SEA_CELLS;
    let wave = sea_modes[first + z * SEA_SIZE + x];
    if (wave.z == 0.0) { return SeaCell(vec4<f32>(0.0), vec4<f32>(0.0)); }
    let mirror = sea_modes[first + ((SEA_SIZE - z) % SEA_SIZE) * SEA_SIZE + (SEA_SIZE - x) % SEA_SIZE];
    let angle = SEA_TAU * fract(wave.z * sea_params.clock.x);
    let c = cos(angle);
    let s = sin(angle);
    let h = vec2<f32>(wave.x * c + wave.y * s, wave.y * c - wave.x * s)
          + vec2<f32>(mirror.x * c + mirror.y * s, mirror.x * s - mirror.y * c);
    let m = vec2<f32>(vec2<i32>(vec2<u32>(x, z)) - select(vec2<i32>(0), vec2<i32>(256), vec2<u32>(x, z) >= vec2<u32>(128u)));
    let axis = sea_params.cascade[cascade].xy;
    let k = SEA_TAU * vec2<f32>(axis.x * m.x - axis.y * m.y, axis.y * m.x + axis.x * m.y);
    let side = k * (sea_params.clock.w / length(k));
    var out: SeaCell;
    out.a = vec4<f32>(h * (1.0 - side.x), vec2<f32>(-h.y, h.x) * (side.y - k.y * side.x));
    out.b = vec4<f32>(-k.y * h + k.x * vec2<f32>(-h.y, h.x), -k.x * side.x * h - k.y * side.y * vec2<f32>(-h.y, h.x));
    return out;
}

fn sea_transform(lane: u32, values: ptr<function, array<SeaCell, 4>>) {
    var span = 1u;
    for (var stage = 0u; stage < 4u; stage++) {
        let part = lane % span;
        let angle = SEA_TAU * f32(part) / f32(span * 4u);
        for (var r = 1u; r < 4u; r++) {
            let w = vec2<f32>(cos(angle * f32(r)), sin(angle * f32(r)));
            (*values)[r].a = sea_turn((*values)[r].a, w);
            (*values)[r].b = sea_turn((*values)[r].b, w);
        }
        let quarter = vec2<f32>(0.0, 1.0);
        let a0 = (*values)[0].a + (*values)[2].a;
        let a1 = (*values)[0].a - (*values)[2].a;
        let a2 = (*values)[1].a + (*values)[3].a;
        let a3 = sea_turn((*values)[1].a - (*values)[3].a, quarter);
        let b0 = (*values)[0].b + (*values)[2].b;
        let b1 = (*values)[0].b - (*values)[2].b;
        let b2 = (*values)[1].b + (*values)[3].b;
        let b3 = sea_turn((*values)[1].b - (*values)[3].b, quarter);
        (*values)[0] = SeaCell(a0 + a2, b0 + b2);
        (*values)[1] = SeaCell(a1 + a3, b1 + b3);
        (*values)[2] = SeaCell(a0 - a2, b0 - b2);
        (*values)[3] = SeaCell(a1 - a3, b1 - b3);
        if (stage < 3u) {
            let to = (lane / span) * span * 4u + part;
            for (var r = 0u; r < 4u; r++) {
                sea_line_a[to + r * span] = (*values)[r].a;
                sea_line_b[to + r * span] = (*values)[r].b;
            }
            workgroupBarrier();
            for (var r = 0u; r < 4u; r++) {
                (*values)[r] = SeaCell(sea_line_a[lane + r * 64u], sea_line_b[lane + r * 64u]);
            }
            workgroupBarrier();
        }
        span *= 4u;
    }
}

@compute @workgroup_size(64)
fn cs_sea_rows(@builtin(workgroup_id) group: vec3<u32>, @builtin(local_invocation_index) lane: u32) {
    var values: array<SeaCell, 4>;
    for (var r = 0u; r < 4u; r++) { values[r] = sea_mode(group.y, lane + r * 64u, group.x); }
    sea_transform(lane, &values);
    let first = 2u * (group.y * SEA_CELLS + group.x * SEA_SIZE);
    for (var r = 0u; r < 4u; r++) {
        sea_work[first + 2u * (lane + r * 64u)] = values[r].a;
        sea_work[first + 2u * (lane + r * 64u) + 1u] = values[r].b;
    }
}

@compute @workgroup_size(64)
fn cs_sea_columns(@builtin(workgroup_id) group: vec3<u32>, @builtin(local_invocation_index) lane: u32) {
    var values: array<SeaCell, 4>;
    let first = group.y * SEA_CELLS + group.x;
    for (var r = 0u; r < 4u; r++) {
        let at = 2u * (first + (lane + r * 64u) * SEA_SIZE);
        values[r] = SeaCell(sea_work[at], sea_work[at + 1u]);
    }
    sea_transform(lane, &values);
    for (var r = 0u; r < 4u; r++) {
        let at = 2u * (first + (lane + r * 64u) * SEA_SIZE);
        sea_work[at] = values[r].a;
        sea_work[at + 1u] = values[r].b;
    }
}

// How hard waves squeeze the water sideways: how much smaller they make a
// patch of it, from the determinant of the motion's Jacobian.
fn sea_squeeze(cell: u32) -> f32 {
    let b = sea_work[2u * cell + 1u];
    let turned = sea_work[2u * cell].w;
    let area = (1.0 + b.z) * (1.0 + b.w) - turned * turned;
    return clamp((1.0 - area) * sea_params.foam[cell / SEA_CELLS].y, 0.0, 1.0);
}

// Foam forgets at a constant rate. What broke longer ago than it lasts leaves
// nothing, so replaying that long gives the same foam as having run forever.
@compute @workgroup_size(64)
fn cs_sea_foam(@builtin(global_invocation_id) id: vec3<u32>) {
    let cell = id.x + id.y * 65536u;
    if (cell >= SEA_CASCADES * SEA_CELLS) { return; }
    sea_foam[cell] = max(sea_squeeze(cell), max(0.0, sea_foam[cell] - sea_params.clock.z));
}

@compute @workgroup_size(64)
fn cs_sea_calm(@builtin(global_invocation_id) id: vec3<u32>) {
    let cell = id.x + id.y * 65536u;
    if (cell < SEA_CASCADES * SEA_CELLS) { sea_foam[cell] = 0.0; }
}

fn sea_pack(v: vec4<f32>) -> vec2<u32> { return vec2<u32>(pack2x16float(v.xy), pack2x16float(v.zw)); }
fn sea_unpack(v: vec2<u32>) -> vec4<f32> { return vec4<f32>(unpack2x16float(v.x), unpack2x16float(v.y)); }

@compute @workgroup_size(64)
fn cs_sea_maps(@builtin(global_invocation_id) id: vec3<u32>) {
    let cell = id.x + id.y * 65536u;
    if (cell >= SEA_CASCADES * SEA_CELLS) { return; }
    let a = sea_work[2u * cell];
    let b = sea_work[2u * cell + 1u];
    let foam = max(sea_squeeze(cell), max(0.0, sea_foam[cell] - sea_params.clock.y));
    let at = (cell / SEA_CELLS) * SEA_CHAIN + cell % SEA_CELLS;
    sea_chain[at] = sea_pack(vec4<f32>(a.y, a.x, a.z, 0.0));
    sea_chain[SEA_CASCADES * SEA_CHAIN + at] = sea_pack(vec4<f32>(b.x, b.y, b.z + b.w, foam));
}

// One level from the one before. The number of workgroups says which.
@compute @workgroup_size(8, 8)
fn cs_sea_levels(@builtin(global_invocation_id) id: vec3<u32>, @builtin(num_workgroups) groups: vec3<u32>) {
    let side = groups.x * 8u;
    let level = 8u - firstLeadingBit(side);
    let first = id.z * SEA_CHAIN;
    let start = first + sea_level_start(level - 1u) + 2u * (id.y * 2u * side + id.x);
    let sum = sea_unpack(sea_chain[start]) + sea_unpack(sea_chain[start + 1u])
            + sea_unpack(sea_chain[start + 2u * side]) + sea_unpack(sea_chain[start + 2u * side + 1u]);
    sea_chain[first + sea_level_start(level) + id.y * side + id.x] = sea_pack(0.25 * sum);
}
