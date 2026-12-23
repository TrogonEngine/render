// Per-pixel indirect diffuse light, second stage: accumulate each cell over
// frames (cs_accumulate), then smooth it over ever wider neighbourhoods
// that stay on its surface (cs_smooth1 to cs_smooth8).
#include "frame.wgsl"
#include "pixel_gi_compute.wgsl"
#include "pixel_gi_data.wgsl"

const PG_FRAMES: f32 = 32.0;

fn pg_word(i: u32) -> u32 { return pg_data[i]; }

fn pg_store(i: u32, l: PgLight) {
    let w = pg_encode(l);
    pg_data[i] = w.x;
    pg_data[i + 1u] = w.y;
    pg_data[i + 2u] = w.z;
    pg_data[i + 3u] = w.w;
}

// The view-space position of a cell's pixel.
fn pg_position(cell: vec2<i32>) -> vec3<f32> {
    let px = pg_pixel(cell);
    let uv = (vec2<f32>(px) + 0.5) * frame.viewport.zw;
    let v = frame.inv_proj * vec4<f32>(uv.x * 2.0 - 1.0, 1.0 - uv.y * 2.0, max(textureLoad(pg_depth, px, 0), 1e-7), 1.0);
    return v.xyz / v.w;
}

// Turns a view-space vector to world space. Written out, since the DXIL
// writer cannot take a vector times a matrix apart.
fn pg_unrotate(v: vec3<f32>) -> vec3<f32> {
    return vec3<f32>(dot(v, frame.view[0].xyz), dot(v, frame.view[1].xyz), dot(v, frame.view[2].xyz));
}

fn pg_blend(a: PgLight, b: PgLight, k: f32) -> PgLight {
    return PgLight(mix(a.moment, b.moment, k), mix(a.chroma, b.chroma, k), 0.0);
}

@compute @workgroup_size(8, 8)
fn cs_accumulate(@builtin(global_invocation_id) id: vec3<u32>) {
    let cells = pg_cells();
    let cell = vec2<i32>(id.xy);
    if (any(cell >= cells)) { return; }
    let here = pg_surface(pg_at(pg_surfaces(false), 2u, cell, cells.x));
    let kept_at = pg_at(pg_history(false), 4u, cell, cells.x);
    let out_at = pg_at(PG_B, 4u, cell, cells.x);
    if (here.z <= 0.0) {
        let none = PgLight(vec4<f32>(0.0), vec2<f32>(0.0), 0.0);
        pg_store(kept_at, none);
        pg_store(out_at, none);
        return;
    }
    let raw = pg_light(pg_at(PG_A, 4u, cell, cells.x));

    // The last frame's estimate for the same place, from the cells around it
    // that saw the same surface.
    var past = PgLight(vec4<f32>(0.0), vec2<f32>(0.0), 0.0);
    var frames = 0.0;
    var home = vec2<i32>(0);
    let old_cells = pg_old_cells();
    let view = pg_position(cell);
    let world = pg_unrotate(view - frame.view[3].xyz);
    // A slanted surface changes depth quickly between cells.
    let slant = max(0.1, abs(dot(here.n, normalize(pg_unrotate(view)))));
    if (pg_has_history()) {
        let old = pg_reproject(world);
        if (old.z > 0.0) {
            let grid = (old.xy - 0.5) * 0.5;
            home = vec2<i32>(floor(grid + 0.5));
            let base = vec2<i32>(floor(grid));
            let f = fract(grid);
            var weight = 0.0;
            for (var k = 0; k < 4; k++) {
                let bit = vec2<i32>(k & 1, k >> 1u);
                let c = base + bit;
                if (any(c < vec2<i32>(0)) || any(c >= old_cells)) { continue; }
                let s = pg_surface(pg_at(pg_surfaces(true), 2u, c, old_cells.x));
                if (s.z <= 0.0 || abs(s.z - old.z) > 0.01 * old.z / slant || dot(s.n, here.n) < 0.8) { continue; }
                let side = select(vec2<f32>(1.0) - f, f, bit == vec2<i32>(1));
                let w = side.x * side.y + 0.0001;
                let l = pg_light(pg_at(pg_history(true), 4u, c, old_cells.x));
                past.moment += l.moment * w;
                past.chroma += l.chroma * w;
                frames += l.extra * w;
                weight += w;
            }
            if (weight > 0.01) {
                past.moment /= weight;
                past.chroma /= weight;
                frames /= weight;
            } else {
                frames = 0.0;
            }
        }
    }

    // Compare this frame's samples nearby with the past there. A difference
    // that noise cannot explain means the light changed: forget faster.
    var now = 0.0;
    var square = 0.0;
    var then = 0.0;
    var count = 0.0;
    var compared = 0.0;
    var now_compared = 0.0;
    for (var y = -2; y <= 2; y++) {
        for (var x = -2; x <= 2; x++) {
            let off = vec2<i32>(x, y);
            let c = cell + off;
            if (any(c < vec2<i32>(0)) || any(c >= cells)) { continue; }
            let s = pg_surface(pg_at(pg_surfaces(false), 2u, c, cells.x));
            if (s.z <= 0.0 || abs(s.z - here.z) > 0.05 * here.z / slant || dot(s.n, here.n) < 0.7) { continue; }
            let l = pg_light(pg_at(PG_A, 4u, c, cells.x)).moment.w;
            now += l;
            square += l * l;
            count += 1.0;
            let o = home + off;
            if (frames <= 0.0 || any(o < vec2<i32>(0)) || any(o >= old_cells)) { continue; }
            let b = pg_surface(pg_at(pg_surfaces(true), 2u, o, old_cells.x));
            if (b.z <= 0.0 || abs(b.z - here.z) > 0.1 * here.z / slant || dot(b.n, here.n) < 0.7) { continue; }
            then += pg_light(pg_at(pg_history(true), 4u, o, old_cells.x)).moment.w;
            now_compared += l;
            compared += 1.0;
        }
    }
    let mean = now / count;
    let spread = max(square / count - mean * mean, 0.0);
    if (compared >= 5.0) {
        let a = now_compared / compared;
        let b = then / compared;
        let limit = 3.0 * sqrt(spread / compared) + 0.05 * (a + b) + 0.00001;
        let gap = abs(a - b);
        if (gap > limit) { frames *= (limit / gap) * (limit / gap); }
    }

    frames = min(frames, PG_FRAMES - 1.0) + 1.0;
    var kept = pg_blend(past, raw, 1.0 / frames);
    kept.extra = frames;
    pg_store(kept_at, kept);
    // The variance left after accumulation. A few samples say little, about
    // the cell or its variance: then let the smoothing reach further, and
    // pull lone bright cells to the range around them. This is only for
    // display, the history keeps their light.
    let few = 1.0 / frames;
    kept.extra = select(spread, max(spread, mean * mean), count < 6.0) * few * (1.0 + 16.0 * few);
    let ceiling = mean + 2.0 * sqrt(spread * few);
    if (frames < 8.0 && kept.moment.w > ceiling) {
        let cut = ceiling / kept.moment.w;
        kept.moment *= cut;
        kept.chroma *= cut;
    }
    pg_store(out_at, kept);
}

fn pg_smooth(cell: vec2<i32>, reach: i32, source: u32, dest: u32) {
    let cells = pg_cells();
    if (any(cell >= cells)) { return; }
    let here = pg_surface(pg_at(pg_surfaces(false), 2u, cell, cells.x));
    var sum = pg_light(pg_at(source, 4u, cell, cells.x));
    if (here.z > 0.0) {
        let p = pg_position(cell);
        let n = (frame.view * vec4<f32>(here.n, 0.0)).xyz;
        let level = sum.moment.w;
        let tint = sum.chroma;
        let tolerance = 2.0 * sqrt(max(sum.extra, 0.0)) + 0.01 * level + 0.00001;
        var weight = 1.0;
        for (var y = -1; y <= 1; y++) {
            for (var x = -1; x <= 1; x++) {
                if (x == 0 && y == 0) { continue; }
                let c = cell + vec2<i32>(x, y) * reach;
                if (any(c < vec2<i32>(0)) || any(c >= cells)) { continue; }
                let s = pg_surface(pg_at(pg_surfaces(false), 2u, c, cells.x));
                if (s.z <= 0.0) { continue; }
                let flat_part = max(0.0, 1.0 - abs(dot(n, pg_position(c) - p)) / (0.01 * here.z + 0.002));
                let facing = pow(max(dot(s.n, here.n), 0.0), 16.0);
                let l = pg_light(pg_at(source, 4u, c, cells.x));
                let w = select(0.5, 0.25, x != 0 && y != 0) * flat_part * facing * exp(-(abs(l.moment.w - level) + length(l.chroma - tint)) / tolerance);
                sum.moment += l.moment * w;
                sum.chroma += l.chroma * w;
                sum.extra += l.extra * w * w;
                weight += w;
            }
        }
        sum.moment /= weight;
        sum.chroma /= weight;
        sum.extra /= weight * weight;
    }
    pg_store(pg_at(dest, 4u, cell, cells.x), sum);
}

@compute @workgroup_size(8, 8)
fn cs_smooth1(@builtin(global_invocation_id) id: vec3<u32>) { pg_smooth(vec2<i32>(id.xy), 1, PG_B, PG_A); }

@compute @workgroup_size(8, 8)
fn cs_smooth2(@builtin(global_invocation_id) id: vec3<u32>) { pg_smooth(vec2<i32>(id.xy), 2, PG_A, PG_B); }

@compute @workgroup_size(8, 8)
fn cs_smooth4(@builtin(global_invocation_id) id: vec3<u32>) { pg_smooth(vec2<i32>(id.xy), 4, PG_B, PG_A); }

@compute @workgroup_size(8, 8)
fn cs_smooth8(@builtin(global_invocation_id) id: vec3<u32>) { pg_smooth(vec2<i32>(id.xy), 8, PG_A, PG_B); }
