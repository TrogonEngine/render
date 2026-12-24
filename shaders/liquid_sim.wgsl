// A liquid of particles that keep their distance: Macklin and Mueller 2013,
// Position Based Fluids. Walls count towards the density as if they were
// full of liquid, after Harada et al. 2007, Smoothed Particle Hydrodynamics
// in Complex Shapes. Foam follows Ihmsen et al. 2012, Unified Spray, Foam and
// Air Bubbles for Particle-Based Fluids.
#include "liquid_compute.wgsl"
#include "liquid_share.wgsl"

const LIQUID_BLOCK: u32 = 256u;

fn liquid_starts() -> u32 { return 1u; }
fn liquid_fills() -> u32 { return 2u + liquid.grid.w; }
fn liquid_sums() -> u32 { return 3u + 2u * liquid.grid.w; }

struct LiquidWall { dist: f32, normal: vec3<f32>, pace: vec3<f32>, friction: f32 };

fn liquid_shape(i: u32, p: vec3<f32>) -> LiquidWall {
    let s = liquid.shapes[i];
    let kind = u32(s.b.w) & 3u;
    var out: LiquidWall;
    var d = p - s.a.xyz;
    if (kind == 1u) {
        let q = vec3<f32>(dot(d, s.x.xyz), dot(d, s.y.xyz), dot(d, s.z.xyz));
        let e = abs(q) - s.b.xyz;
        var n = max(e, vec3<f32>(0.0));
        let away = length(n);
        out.dist = away - s.a.w;
        if (away < 1e-6) {
            // Inside: out through the nearest side.
            let top = max(e.x, max(e.y, e.z));
            out.dist = top - s.a.w;
            n = select(vec3<f32>(0.0), vec3<f32>(1.0), e == vec3<f32>(top));
        }
        n = normalize(n) * select(vec3<f32>(-1.0), vec3<f32>(1.0), q >= vec3<f32>(0.0));
        out.normal = n.x * s.x.xyz + n.y * s.y.xyz + n.z * s.z.xyz;
    } else {
        if (kind == 2u) {
            let axis = s.b.xyz - s.a.xyz;
            d -= axis * clamp(dot(d, axis) / max(dot(axis, axis), 1e-8), 0.0, 1.0);
        }
        let away = length(d);
        out.dist = away - s.a.w;
        out.normal = select(vec3<f32>(0.0, 1.0, 0.0), d / max(away, 1e-6), away > 1e-6);
    }
    out.pace = s.drive.xyz + cross(s.spin.xyz, p - s.a.xyz);
    out.friction = s.x.w;
    return out;
}

fn liquid_field(q: vec3<f32>) -> f32 {
    let n = liquid.field_size.xyz;
    let p = clamp(q, vec3<f32>(0.0), vec3<f32>(n - vec3<u32>(1u)));
    let base = min(vec3<u32>(p), n - vec3<u32>(2u));
    let f = p - vec3<f32>(base);
    var sum = 0.0;
    for (var k = 0u; k < 8u; k++) {
        let corner = vec3<u32>(k & 1u, (k >> 1u) & 1u, k >> 2u);
        let w = select(1.0 - f, f, corner == vec3<u32>(1u));
        let v = base + corner;
        sum += w.x * w.y * w.z * field[v.x + n.x * (v.y + n.y * v.z)];
    }
    return sum + length(q - p) / liquid.field.w;
}

fn liquid_ground(p: vec3<f32>) -> LiquidWall {
    var out: LiquidWall;
    out.dist = 1e6;
    out.normal = vec3<f32>(0.0, 1.0, 0.0);
    if (liquid.field.w <= 0.0) { return out; }
    let q = (p - liquid.field.xyz) * liquid.field.w;
    out.dist = liquid_field(q);
    if (out.dist > liquid.kernel.x * 1.5) { return out; }
    let e = vec2<f32>(0.5, 0.0);
    let g = vec3<f32>(liquid_field(q + e.xyy) - liquid_field(q - e.xyy), liquid_field(q + e.yxy) - liquid_field(q - e.yxy),
                      liquid_field(q + e.yyx) - liquid_field(q - e.yyx));
    if (dot(g, g) > 1e-12) { out.normal = normalize(g); }
    out.friction = 0.15;
    return out;
}

// Pushes a point out of everything solid.
fn liquid_push(at: vec3<f32>) -> vec3<f32> {
    let r = liquid.lo.w;
    var p = at;
    for (var i = 0u; i < liquid.count.w; i++) {
        if (liquid.shapes[i].b.w > 3.5) { continue; }
        let w = liquid_shape(i, p);
        if (w.dist < r) { p += w.normal * (r - w.dist); }
    }
    let g = liquid_ground(p);
    if (g.dist < r) { p += g.normal * (r - g.dist); }
    if (liquid.hi.w < 0.5) {
        p = clamp(p, liquid.lo.xyz + r, liquid.hi.xyz - r);
    } else {
        p.y = max(p.y, liquid.lo.y + r);
    }
    return p;
}

fn liquid_gone(p: vec3<f32>) -> bool {
    for (var i = 0u; i < liquid.count.w; i++) {
        if (liquid.shapes[i].b.w > 3.5 && liquid_shape(i, p).dist < 0.0) { return true; }
    }
    return any(p < liquid.lo.xyz) || any(p > liquid.hi.xyz) || any(p != p);
}

fn liquid_cell(p: vec3<f32>) -> vec3<i32> {
    return clamp(vec3<i32>((p - liquid.lo.xyz) / liquid.kernel.x), vec3<i32>(0), vec3<i32>(liquid.grid.xyz) - 1);
}
fn liquid_index(c: vec3<i32>) -> u32 {
    return u32(c.x) + liquid.grid.x * (u32(c.y) + liquid.grid.y * u32(c.z));
}

@compute @workgroup_size(64)
fn cs_liquid_clear(@builtin(global_invocation_id) id: vec3<u32>) {
    if (id.x < 2u * liquid.grid.w + 2u) { atomicStore(&cells[1u + id.x], 0u); }
}

@compute @workgroup_size(64)
fn cs_liquid_add(@builtin(global_invocation_id) id: vec3<u32>) {
    if (id.x >= liquid.count.z) { return; }
    let slot = atomicAdd(&cells[0], 1u);
    if (slot >= liquid.count.y) { return; }
    let v = added[2u * id.x + 1u];
    place[slot] = vec4<f32>(added[2u * id.x].xyz, v.w);
    speed[slot] = vec4<f32>(v.xyz, 0.0);
}

fn liquid_ahead(i: u32) -> vec3<f32> {
    return liquid_push(place[i].xyz + speed[i].xyz * liquid.step.x);
}

@compute @workgroup_size(64)
fn cs_liquid_count(@builtin(global_invocation_id) id: vec3<u32>) {
    if (id.x >= min(atomicLoad(&cells[0]), liquid.count.x)) { return; }
    var v = speed[id.x].xyz + liquid.gravity.xyz * liquid.step.x;
    v *= min(1.0, liquid.gravity.w / max(length(v), 1e-6));
    speed[id.x] = vec4<f32>(v, 0.0);
    var cell = liquid.grid.w; // of those that leave
    if (!liquid_gone(place[id.x].xyz)) { cell = liquid_index(liquid_cell(liquid_ahead(id.x))); }
    atomicAdd(&cells[liquid_starts() + cell], 1u);
}

// Counts become the place where each cell starts.
var<workgroup> liquid_run: array<u32, 256>;

@compute @workgroup_size(256)
fn cs_liquid_scan(@builtin(local_invocation_index) k: u32, @builtin(workgroup_id) group: vec3<u32>) {
    let at = group.x * LIQUID_BLOCK + k;
    let mine = select(0u, atomicLoad(&cells[liquid_starts() + min(at, liquid.grid.w)]), at <= liquid.grid.w);
    liquid_run[k] = mine;
    for (var bit = 1u; bit < LIQUID_BLOCK; bit <<= 1u) {
        workgroupBarrier();
        // Each half block adds the last sum of the half before it.
        if ((k & bit) != 0u) { liquid_run[k] += liquid_run[(k & ~(2u * bit - 1u)) + bit - 1u]; }
    }
    workgroupBarrier();
    if (at <= liquid.grid.w) { atomicStore(&cells[liquid_starts() + at], liquid_run[k] - mine); }
    if (k == LIQUID_BLOCK - 1u) { atomicStore(&cells[liquid_sums() + group.x], liquid_run[k]); }
}

@compute @workgroup_size(1)
fn cs_liquid_sums() {
    var sum = 0u;
    for (var i = 0u; i * LIQUID_BLOCK <= liquid.grid.w; i++) {
        let n = atomicLoad(&cells[liquid_sums() + i]);
        atomicStore(&cells[liquid_sums() + i], sum);
        sum += n;
    }
}

@compute @workgroup_size(64)
fn cs_liquid_starts(@builtin(global_invocation_id) id: vec3<u32>) {
    if (id.x > liquid.grid.w) { return; }
    atomicAdd(&cells[liquid_starts() + id.x], atomicLoad(&cells[liquid_sums() + id.x / LIQUID_BLOCK]));
}

@compute @workgroup_size(64)
fn cs_liquid_sort(@builtin(global_invocation_id) id: vec3<u32>) {
    if (id.x >= min(atomicLoad(&cells[0]), liquid.count.x) || liquid_gone(place[id.x].xyz)) { return; }
    let p = liquid_ahead(id.x);
    let cell = liquid_index(liquid_cell(p));
    let slot = atomicLoad(&cells[liquid_starts() + cell]) + atomicAdd(&cells[liquid_fills() + cell], 1u);
    old_place[slot] = place[id.x];
    old_speed[slot] = speed[id.x];
    guess[slot] = vec4<f32>(p, 0.0);
}

@compute @workgroup_size(1)
fn cs_liquid_live() {
    atomicStore(&cells[0], atomicLoad(&cells[liquid_starts() + liquid.grid.w]));
}

fn liquid_live() -> u32 { return atomicLoad(&cells[0]); }

// The first and the last particle of a row of three cells along X, which
// lie next to each other.
fn liquid_row(c: vec3<i32>, k: u32) -> vec2<u32> {
    let y = c.y + i32(k % 3u) - 1;
    let z = c.z + i32(k / 3u) - 1;
    let n = vec3<i32>(liquid.grid.xyz);
    if (y < 0 || z < 0 || y >= n.y || z >= n.z) { return vec2<u32>(0u); }
    let a = liquid_index(vec3<i32>(max(c.x - 1, 0), y, z));
    let b = liquid_index(vec3<i32>(min(c.x + 1, n.x - 1), y, z));
    return vec2<u32>(atomicLoad(&cells[liquid_starts() + a]), atomicLoad(&cells[liquid_starts() + b + 1u]));
}

struct LiquidFill { density: f32, slope: vec3<f32> };

// What a wall at a distance adds: the share of the kernel behind it.
fn liquid_behind(w: LiquidWall) -> LiquidFill {
    var out: LiquidFill;
    let t = clamp(w.dist / liquid.kernel.x, 0.0, 1.0);
    if (t >= 1.0) { return out; }
    let s = t * t;
    out.density = 0.5 - 1.23047 * t * (1.0 + s * (-1.33333 + s * (1.2 + s * (-0.571429 + s * 0.111111))));
    let e = (1.0 - s) * (1.0 - s);
    out.slope = w.normal * (-1.23047 * e * e / liquid.kernel.x);
    return out;
}

fn liquid_walls(p: vec3<f32>) -> LiquidFill {
    var sum = liquid_behind(liquid_ground(p));
    for (var i = 0u; i < liquid.count.w; i++) {
        if (liquid.shapes[i].b.w > 3.5) { continue; }
        let one = liquid_behind(liquid_shape(i, p));
        sum.density += one.density;
        sum.slope += one.slope;
    }
    for (var a = 0u; a < 6u; a++) {
        if (liquid.hi.w > 0.5 && a != 1u) { continue; }
        var w: LiquidWall;
        let k = a % 3u;
        if (a < 3u) { w.dist = p[k] - liquid.lo[k]; w.normal[k] = 1.0; } else { w.dist = liquid.hi[k] - p[k]; w.normal[k] = -1.0; }
        let one = liquid_behind(w);
        sum.density += one.density;
        sum.slope += one.slope;
    }
    return sum;
}

fn liquid_near(d: vec3<f32>) -> f32 {
    let r2 = dot(d, d) / (liquid.kernel.x * liquid.kernel.x);
    let t = max(0.0, 1.0 - r2);
    return liquid.kernel.y * t * t * t;
}
// The slope of the spiky kernel, which does not vanish between close ones.
fn liquid_slope(d: vec3<f32>) -> vec3<f32> {
    let r = length(d);
    if (r >= liquid.kernel.x || r < 1e-6) { return vec3<f32>(0.0); }
    let t = 1.0 - r / liquid.kernel.x;
    return d * (-liquid.kernel.w * t * t / r);
}

@compute @workgroup_size(64)
fn cs_liquid_press(@builtin(global_invocation_id) id: vec3<u32>) {
    let i = id.x;
    if (i >= liquid_live()) { return; }
    let p = guess[i].xyz;
    let c = liquid_cell(p);
    let wall = liquid_walls(p);
    var density = wall.density;
    var own = wall.slope;
    var sum = 0.0;
    for (var k = 0u; k < 9u; k++) {
        let row = liquid_row(c, k);
        for (var j = row.x; j < row.y; j++) {
            let d = p - guess[j].xyz;
            density += liquid_near(d);
            if (j == i) { continue; }
            let g = liquid_slope(d);
            own += g;
            sum += dot(g, g);
        }
    }
    // Only a little pull where particles are sparse: a splash must part.
    let over = max(density - 1.0, -liquid.step.z);
    guess[i].w = -over / (sum + dot(own, own) + liquid.kernel.z);
}

@compute @workgroup_size(64)
fn cs_liquid_part(@builtin(global_invocation_id) id: vec3<u32>) {
    let i = id.x;
    if (i >= liquid_live()) { return; }
    let p = guess[i].xyz;
    let mine = guess[i].w;
    let c = liquid_cell(p);
    var shift = 2.0 * mine * liquid_walls(p).slope;
    for (var k = 0u; k < 9u; k++) {
        let row = liquid_row(c, k);
        for (var j = row.x; j < row.y; j++) {
            if (j == i) { continue; }
            let d = p - guess[j].xyz;
            if (dot(d, d) < 1e-10) {
                // Two in one place: apart by their numbers.
                shift.y += select(-1.0, 1.0, i > j) * 0.01 * liquid.kernel.x;
                continue;
            }
            shift += (mine + guess[j].w) * liquid_slope(d);
        }
    }
    let far = 0.12 * liquid.kernel.x;
    shift *= min(1.0, far / max(length(shift), 1e-9));
    place[i] = vec4<f32>(liquid_push(p + shift), 0.0);
}

@compute @workgroup_size(64)
fn cs_liquid_keep(@builtin(global_invocation_id) id: vec3<u32>) {
    if (id.x < liquid_live()) { guess[id.x] = vec4<f32>(place[id.x].xyz, 0.0); }
}

@compute @workgroup_size(64)
fn cs_liquid_finish(@builtin(global_invocation_id) id: vec3<u32>) {
    let i = id.x;
    if (i >= liquid.count.x) { return; }
    if (i >= liquid_live()) {
        place[i] = vec4<f32>(0.0, 0.0, 0.0, -1.0);
        return;
    }
    let p = guess[i].xyz;
    let rate = 1.0 / liquid.step.x;
    var v = (p - old_place[i].xyz) * rate;
    let c = liquid_cell(p);
    var drift = vec3<f32>(0.0);
    var density = 0.0;
    var air = 0.0;
    var toward = vec3<f32>(0.0);
    for (var k = 0u; k < 9u; k++) {
        let row = liquid_row(c, k);
        for (var j = row.x; j < row.y; j++) {
            if (j == i) { continue; }
            let d = p - guess[j].xyz;
            let w = liquid_near(d);
            if (w <= 0.0) { continue; }
            let dv = v - (guess[j].xyz - old_place[j].xyz) * rate;
            density += w;
            drift -= w * dv;
            toward += w * d;
            // Water that meets itself traps air.
            let pace = length(dv);
            air += w * max(0.0, pace - dot(dv, d) / max(length(d), 1e-6)) * 0.5;
        }
    }
    v += drift * liquid.step.y;
    // Walls slow what slides along them.
    for (var k = 0u; k < liquid.count.w; k++) {
        if (liquid.shapes[k].b.w > 3.5) { continue; }
        let w = liquid_shape(k, p);
        if (w.dist < liquid.lo.w * 1.5) {
            let slip = v - w.pace;
            v -= (slip - w.normal * dot(slip, w.normal)) * min(1.0, w.friction * 60.0 * liquid.step.x);
        }
    }
    if (liquid_ground(p).dist < liquid.lo.w * 1.5 || p.y < liquid.lo.y + 1.5 * liquid.lo.w) { v *= 1.0 - min(1.0, 2.0 * liquid.step.x); }
    // Foam forms near the surface of fast water, spray more easily, and
    // fades slowly where the water calms down.
    let open = clamp((0.92 - density) * 4.0, 0.0, 1.0) + 0.4 * clamp(length(toward) / (0.1 * liquid.kernel.x), 0.0, 1.0);
    let fast = clamp((dot(v, v) - 1.0) / 8.0, 0.0, 1.0);
    let gain = liquid.froth.x * clamp((air - 0.35) * 1.5, 0.0, 1.0) * fast * min(open, 1.0) * 14.0;
    let foam = clamp((liquid_share(old_place[i].w).x + gain * liquid.step.x) * exp(-liquid.step.x * mix(1.1, 0.35, fast)), 0.0, 1.0);
    // The particle itself is a tenth of the density at rest.
    let company = floor(clamp((density - 0.05) * 2.2, 0.0, 1.0) * 15.0 + 0.5);
    place[i] = vec4<f32>(p, company + 0.98 * foam);
    speed[i] = vec4<f32>(v, 0.0);
}
