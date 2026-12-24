// Smoke and fire in a box: Stam 1999, Stable Fluids, with the advection of
// Selle et al. 2008, An Unconditionally Stable MacCormack Method, and the
// vorticity confinement of Fedkiw et al. 2001, Visual Simulation of Smoke.
#include "plume_smoke_compute.wgsl"

struct SmokeCell { flow: vec4<f32>, heat: f32 }; // velocity and density

fn smoke_unpack(v: vec4<u32>) -> SmokeCell {
    return SmokeCell(vec4<f32>(unpack2x16float(v.x), unpack2x16float(v.y)), unpack2x16float(v.z).x);
}
fn smoke_pack(c: SmokeCell) -> vec4<u32> {
    return vec4<u32>(pack2x16float(c.flow.xy), pack2x16float(c.flow.zw), pack2x16float(vec2<f32>(c.heat, 0.0)), 0u);
}
fn smoke_voxel(i: u32, n: u32) -> vec3<u32> { return vec3<u32>(i % n, (i / n) % n, i / (n * n)); }
fn smoke_edge(p: vec3<u32>, n: u32) -> u32 {
    let q = min(p, vec3<u32>(n - 1u) - p);
    return min(q.x, min(q.y, q.z));
}

struct SmokeTap { mean: SmokeCell, low: SmokeCell, high: SmokeCell };

fn smoke_tap(q: vec3<f32>, n: u32, moved: bool) -> SmokeTap {
    let p = clamp(q, vec3<f32>(0.0), vec3<f32>(f32(n - 1u)));
    let base = min(vec3<u32>(p), vec3<u32>(n - 2u));
    let f = p - vec3<f32>(base);
    var out: SmokeTap;
    out.low = SmokeCell(vec4<f32>(1e9), 1e9);
    out.high = SmokeCell(vec4<f32>(-1e9), -1e9);
    for (var k = 0u; k < 8u; k++) {
        let corner = vec3<u32>(k & 1u, (k >> 1u) & 1u, k >> 2u);
        let w3 = select(1.0 - f, f, corner == vec3<u32>(1u));
        let w = w3.x * w3.y * w3.z;
        let v = base + corner;
        let at = v.x + n * (v.y + n * v.z);
        var c: SmokeCell;
        if (moved) { c = smoke_unpack(smoke_moved[at]); } else { c = smoke_unpack(smoke_old[at]); }
        out.mean.flow += w * c.flow;
        out.mean.heat += w * c.heat;
        out.low = SmokeCell(min(out.low.flow, c.flow), min(out.low.heat, c.heat));
        out.high = SmokeCell(max(out.high.flow, c.flow), max(out.high.heat, c.heat));
    }
    return out;
}

@compute @workgroup_size(64)
fn cs_smoke_reset(@builtin(global_invocation_id) id: vec3<u32>) {
    let n = smoke.grid.x;
    if (id.x >= n * n * n) { return; }
    smoke_new[id.x] = vec4<u32>(0u);
    smoke_push[id.x] = vec2<f32>(0.0);
}

@compute @workgroup_size(64)
fn cs_smoke_carry(@builtin(global_invocation_id) id: vec3<u32>) {
    let n = smoke.grid.x;
    if (id.x >= n * n * n) { return; }
    let p = vec3<f32>(smoke_voxel(id.x, n));
    let v = smoke_unpack(smoke_old[id.x]).flow.xyz;
    smoke_moved[id.x] = smoke_pack(smoke_tap(p - v * (smoke.step.x * smoke.step.y), n, false).mean);
}

fn smoke_hash(p: vec3<f32>) -> f32 {
    let q = fract(p * vec3<f32>(0.1031, 0.1030, 0.0973));
    let r = q + dot(q, q.yzx + 33.33);
    return fract((r.x + r.y) * r.z);
}
fn smoke_noise(p: vec3<f32>) -> f32 {
    let base = floor(p);
    let f = p - base;
    let u = f * f * (3.0 - 2.0 * f);
    var sum = 0.0;
    for (var k = 0u; k < 8u; k++) {
        let corner = vec3<f32>(vec3<u32>(k & 1u, (k >> 1u) & 1u, k >> 2u));
        let w = select(1.0 - u, u, corner == vec3<f32>(1.0));
        sum += w.x * w.y * w.z * smoke_hash(base + corner);
    }
    return sum;
}

fn smoke_curl(at: u32, n: u32) -> vec3<f32> {
    let a = smoke_unpack(smoke_old[at + 1u]).flow.xyz - smoke_unpack(smoke_old[at - 1u]).flow.xyz;
    let b = smoke_unpack(smoke_old[at + n]).flow.xyz - smoke_unpack(smoke_old[at - n]).flow.xyz;
    let c = smoke_unpack(smoke_old[at + n * n]).flow.xyz - smoke_unpack(smoke_old[at - n * n]).flow.xyz;
    return 0.5 * smoke.step.y * vec3<f32>(b.z - c.y, c.x - a.z, a.y - b.x);
}

@compute @workgroup_size(64)
fn cs_smoke_force(@builtin(global_invocation_id) id: vec3<u32>) {
    let n = smoke.grid.x;
    if (id.x >= n * n * n) { return; }
    let cell = smoke_voxel(id.x, n);
    let edge = smoke_edge(cell, n);
    let dt = smoke.step.x;
    let p = vec3<f32>(cell);
    if (edge == 0u) {
        // The sides are open: air flows through them, without smoke.
        let c = smoke_unpack(smoke_moved[id.x]);
        smoke_new[id.x] = smoke_pack(SmokeCell(vec4<f32>(mix(c.flow.xyz, smoke.wind.xyz, 1.0 - exp(-dt * 2.0)), 0.0), 0.0));
        return;
    }
    // Carrying the result back shows the error of the way there. Half of it
    // is taken out, within the values around the start.
    let old = smoke_unpack(smoke_old[id.x]);
    let way = old.flow.xyz * (dt * smoke.step.y);
    let there = smoke_tap(p - way, n, false);
    let back = smoke_tap(p + way, n, true).mean;
    var c: SmokeCell;
    // The velocity keeps some of the error: without it, layers one voxel
    // thick that slide over each other never slow down, and show as streaks.
    let part = vec4<f32>(0.2, 0.2, 0.2, 0.5);
    c.flow = clamp(there.mean.flow + part * (old.flow - back.flow), there.low.flow, there.high.flow);
    c.heat = clamp(there.mean.heat + 0.5 * (old.heat - back.heat), there.low.heat, there.high.heat);

    var v = mix(c.flow.xyz, smoke.wind.xyz, 1.0 - exp(-dt * 0.5));
    var density = c.flow.w * exp(-dt * smoke.wind.w);
    var heat = c.heat * exp(-dt * smoke.cool.x);
    for (var i = 0u; i < smoke.grid.y; i++) {
        let s = smoke.source[i];
        let d = (p - s.xyz) * s.w;
        let r2 = dot(d, d);
        if (r2 >= 1.0) { continue; }
        // What burns or smoulders comes in puffs.
        let q = d * 2.3 + vec3<f32>(f32(i) * 17.0, -smoke.step.z * 3.1, smoke.step.z * 0.9);
        let puff = mix(1.0, 2.2 * smoke_noise(q) * smoke_noise(q * 2.1 + 7.0) * 1.8, min(1.0, smoke.step.w));
        let rate = smoke.rates[i].xyz * (dt * (1.0 - smoothstep(0.0, 1.0, r2)));
        density += rate.x * puff;
        heat += rate.y * puff;
        v.y += rate.z * puff;
        let sway = vec2<f32>(smoke_noise(q.zxy + 31.0), smoke_noise(q.yzx + 57.0)) - 0.5;
        v += vec3<f32>(sway.x, 0.0, sway.y) * (rate.z * 1.4 * smoke.step.w);
    }
    // Eddies that the grid is too coarse to keep turning are fed again.
    if (edge > 2u && smoke.step.w > 0.0) {
        let w = smoke_curl(id.x, n);
        let grow = vec3<f32>(length(smoke_curl(id.x + 1u, n)) - length(smoke_curl(id.x - 1u, n)),
                             length(smoke_curl(id.x + n, n)) - length(smoke_curl(id.x - n, n)),
                             length(smoke_curl(id.x + n * n, n)) - length(smoke_curl(id.x - n * n, n)));
        let size = length(grow);
        if (size > 1e-4) {
            v += cross(grow / size, w) * (dt * smoke.step.w * 3.5 / smoke.step.y);
        }
    }
    v.y += dt * (5.0 * heat + 0.2 * density);
    // Smoke thins out before it meets the side of the box.
    let near = 1.0 - smoothstep(0.0, 0.1 * f32(n), f32(edge));
    density *= exp(-dt * 7.0 * near * near);
    heat *= exp(-dt * 7.0 * near * near);
    smoke_new[id.x] = smoke_pack(SmokeCell(vec4<f32>(clamp(v, vec3<f32>(-30.0), vec3<f32>(30.0)), min(density, 12.0)), min(heat, 8.0)));
}

@compute @workgroup_size(64)
fn cs_smoke_spread(@builtin(global_invocation_id) id: vec3<u32>) {
    let n = smoke.grid.x;
    if (id.x >= n * n * n || smoke_edge(smoke_voxel(id.x, n), n) == 0u) { return; }
    let v = smoke_unpack(smoke_new[id.x]).flow;
    let d = v.x - smoke_unpack(smoke_new[id.x - 1u]).flow.x + v.y - smoke_unpack(smoke_new[id.x - n]).flow.y
          + v.z - smoke_unpack(smoke_new[id.x - n * n]).flow.z;
    // The last step's pressure is a good first guess.
    smoke_push[id.x] = vec2<f32>(smoke_push[id.x].x, d);
}

// Red and black voxels in turn, each from the other colour's newest values,
// going past the solution (successive over-relaxation).
fn smoke_relax(i: u32, colour: u32) {
    let n = smoke.grid.x;
    if (i >= n * n * n) { return; }
    let cell = smoke_voxel(i, n);
    if (((cell.x + cell.y + cell.z) & 1u) != colour || smoke_edge(cell, n) == 0u) { return; }
    let around = smoke_push[i - 1u].x + smoke_push[i + 1u].x + smoke_push[i - n].x + smoke_push[i + n].x
               + smoke_push[i - n * n].x + smoke_push[i + n * n].x;
    let now = smoke_push[i];
    smoke_push[i] = vec2<f32>(mix(now.x, (around - now.y) / 6.0, 1.6), now.y);
}
@compute @workgroup_size(64)
fn cs_smoke_red(@builtin(global_invocation_id) id: vec3<u32>) { smoke_relax(id.x, 0u); }
@compute @workgroup_size(64)
fn cs_smoke_black(@builtin(global_invocation_id) id: vec3<u32>) { smoke_relax(id.x, 1u); }

// Takes the pressure off the velocity, and hands the smoke to the renderer.
@compute @workgroup_size(64)
fn cs_smoke_settle(@builtin(global_invocation_id) id: vec3<u32>) {
    let n = smoke.grid.x;
    if (id.x >= n * n * n) { return; }
    var c = smoke_unpack(smoke_new[id.x]);
    let cell = smoke_voxel(id.x, n);
    let p = smoke_push[id.x].x;
    if (cell.x + 1u < n) { c.flow.x -= smoke_push[id.x + 1u].x - p; }
    if (cell.y + 1u < n) { c.flow.y -= smoke_push[id.x + n].x - p; }
    if (cell.z + 1u < n) { c.flow.z -= smoke_push[id.x + n * n].x - p; }
    smoke_new[id.x] = smoke_pack(c);
    let density = clamp(c.flow.w * smoke.cool.y, 0.0, 1.0);
    // The root keeps faint heat apart, and spreads flames over the colours
    // of a black body.
    let heat = sqrt(clamp(c.heat * smoke.cool.z, 0.0, 1.0));
    smoke_pool[smoke.grid.z + id.x] = u32(density * 65535.0 + 0.5) | (u32(heat * 255.0 + 0.5) << 16u);
}

// Marks the bricks that hold something, so that rays skip the others.
@compute @workgroup_size(64)
fn cs_smoke_index(@builtin(global_invocation_id) id: vec3<u32>) {
    let n = smoke.grid.x;
    let bricks = (n + 6u) / 8u;
    if (id.x >= bricks * bricks * bricks) { return; }
    let first = smoke_voxel(id.x, bricks) * 8u;
    let last = min(first + 8u, vec3<u32>(n - 1u));
    var found = 0u;
    for (var z = first.z; z <= last.z; z++) {
        for (var y = first.y; y <= last.y; y++) {
            for (var x = first.x; x <= last.x; x++) {
                let v = smoke_pool[smoke.grid.z + x + n * (y + n * z)];
                if ((v & 0xffffu) > 24u || (v >> 16u) > 20u) { found = 1u; }
            }
        }
    }
    smoke_pool[smoke.grid.w + id.x] = found;
}
