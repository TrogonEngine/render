// Lens flare. The picture is cut into 32 by 18 tiles. Each tile's light past
// the threshold is one source, at its centre of brightness, and the strongest
// ones draw sprites: a starburst on the source, a ring, and ghosts on the line
// through the middle of the picture. A source that moves from tile to tile
// hands its light over, and one that is covered fades with what is left of it.
#include "frame.wgsl"
#include "look_light_pass.wgsl"
#include "fullscreen.wgsl"

const ACROSS: i32 = 32;
const DOWN: i32 = 18;
const SOURCES: i32 = 12; // the most that are drawn
const GHOSTS: u32 = 8u;
const SPRITES: u32 = 10u;
const TAU: f32 = 6.2831853;

@vertex
fn vs_main(@builtin(vertex_index) i: u32) -> @builtin(position) vec4<f32> {
    return fullscreen(i, 0.0);
}

// fs_tiles: the left half holds a tile's light, the right half where it is, in
// uv, and how much.
@fragment
fn fs_tiles(@builtin(position) pos: vec4<f32>) -> @location(0) vec4<f32> {
    let tile = vec2<i32>(i32(pos.x) % ACROSS, i32(pos.y));
    let size = vec2<i32>(round(1.0 / look.small_size.xy));
    let grid = vec2<i32>(ACROSS, DOWN);
    let first = tile * size / grid;
    let last = (tile + 1) * size / grid;
    var color = vec3<f32>(0.0);
    var at = vec2<f32>(0.0);
    var sum = 0.0;
    for (var y = first.y; y < last.y; y = y + 1) {
        for (var x = first.x; x < last.x; x = x + 1) {
            let c = textureLoad(light_from, vec2<i32>(x, y), 0);
            if (c.a <= 0.0) { continue; }
            color += c.rgb / max(dot(c.rgb, vec3<f32>(0.2126, 0.7152, 0.0722)), 1e-4) * c.a;
            at += (vec2<f32>(f32(x), f32(y)) + 0.5) * c.a;
            sum += c.a;
        }
    }
    let area = 1.0 / f32(size.y * size.y);
    if (i32(pos.x) < ACROSS) { return vec4<f32>(color * area, 1.0); }
    return vec4<f32>(at / max(sum, 1e-6) * look.small_size.xy, 0.0, sum * area);
}

fn tile_light(t: vec2<i32>) -> vec4<f32> {
    return textureLoad(light_from, vec2<i32>(t.x + ACROSS, t.y), 0);
}

// fs_cut finds the strongest light that is not drawn. Taking it off all that
// are lets a source leave the list without a jump. One pass over the tiles
// keeps the largest in order.
@fragment
fn fs_cut(@builtin(position) pos: vec4<f32>) -> @location(0) vec4<f32> {
    var top: array<f32, 13>; // SOURCES and one more
    for (var i = 0; i < ACROSS * DOWN; i = i + 1) {
        let w = tile_light(vec2<i32>(i % ACROSS, i / ACROSS)).w;
        if (w <= top[SOURCES]) { continue; }
        var k = SOURCES;
        while (k > 0) {
            if (top[k - 1] >= w) { break; }
            top[k] = top[k - 1];
            k = k - 1;
        }
        top[k] = w;
    }
    return vec4<f32>(top[SOURCES], 0.0, 0.0, 1.0);
}

struct Sprite {
    @builtin(position) pos: vec4<f32>,
    @location(0) local: vec2<f32>,                          // -1 to 1 over the sprite
    @location(1) @interpolate(flat) light: vec3<f32>,
    @location(2) @interpolate(flat) kind: vec4<f32>,        // 0 ghost, 1 ring, 2 burst; edge softness or size; toward the middle
};

// Where a ghost is on the line from the source (-1) through the middle (0),
// its radius, how bright it is, and how far its colours part.
fn ghost(i: u32) -> vec4<f32> {
    switch i {
        case 0u: { return vec4<f32>(-0.52, 0.055, 0.9, 0.03); }
        case 1u: { return vec4<f32>(-0.24, 0.022, 1.5, 0.05); }
        case 2u: { return vec4<f32>(0.21, 0.038, 1.2, 0.05); }
        case 3u: { return vec4<f32>(0.43, 0.105, 0.55, 0.03); }
        case 4u: { return vec4<f32>(0.62, 0.03, 1.5, 0.08); }
        case 5u: { return vec4<f32>(0.86, 0.17, 0.4, 0.04); }
        case 6u: { return vec4<f32>(1.22, 0.07, 0.8, 0.06); }
        default: { return vec4<f32>(1.55, 0.28, 0.26, 0.05); }
    }
}

// The coats on the glass colour each reflection.
fn coat(i: u32) -> vec3<f32> {
    switch i % 5u {
        case 0u: { return vec3<f32>(0.55, 1.0, 0.78); }
        case 1u: { return vec3<f32>(1.0, 0.72, 0.42); }
        case 2u: { return vec3<f32>(0.62, 0.7, 1.0); }
        case 3u: { return vec3<f32>(1.0, 0.55, 0.62); }
        default: { return vec3<f32>(0.75, 1.0, 0.5); }
    }
}

@vertex
fn vs_sprite(@builtin(vertex_index) v: u32, @builtin(instance_index) n: u32) -> Sprite {
    var out: Sprite;
    out.pos = vec4<f32>(0.0, 0.0, -1.0, 1.0); // outside, for the tiles that draw nothing
    let index = i32(n / SPRITES);
    let tile = vec2<i32>(index % ACROSS, index / ACROSS);
    let source = tile_light(tile);
    let cut = textureLoad(light_more, vec2<i32>(0), 0).r;
    if (source.w <= cut || source.w <= 0.0) { return out; }
    // Two halves of one light must not be brighter than the whole. So take
    // the root of the light around the source, and this tile's share of it.
    let grid = vec2<f32>(f32(ACROSS), f32(DOWN));
    var around = 0.0;
    for (var i = 0; i < 9; i = i + 1) {
        let t = tile + vec2<i32>(i % 3 - 1, i / 3 - 1);
        if (any(t < vec2<i32>(0)) || t.x >= ACROSS || t.y >= DOWN) { continue; }
        let other = tile_light(t);
        let d = (other.xy - source.xy) * grid;
        around += other.w * exp(-dot(d, d) * 1.5);
    }
    let color = textureLoad(light_from, tile, 0).rgb / source.w;
    let aspect = frame.output_size.x * frame.output_size.w;
    let at = vec2<f32>((source.x * 2.0 - 1.0) * aspect, 1.0 - source.y * 2.0); // the picture is 2 high
    // Fade a source before the edge of the picture cuts it off.
    let inside = min(min(source.x, 1.0 - source.x) * aspect, min(source.y, 1.0 - source.y));
    let power = (source.w - cut) / sqrt(max(around, source.w)) * smoothstep(0.0, 0.04, inside);
    let whole = sqrt(max(around, source.w));

    let which = n % SPRITES;
    let scale = exp2(look.flare_look.y);
    var middle = at;
    var half_size = vec2<f32>(0.0);
    var light = power * look.flare.x * look.flare_color.rgb * color;
    out.kind = vec4<f32>(0.0, 0.0, 0.0, 0.0);
    let out_of_axis = length(at) / length(vec2<f32>(aspect, 1.0));
    if (which < GHOSTS) {
        let g = ghost(which);
        middle = at * -g.x;
        half_size = vec2<f32>(g.y * scale * mix(0.75, 1.15, out_of_axis) * 1.12);
        light *= 0.3 * look.flare.z * g.z * coat(which);
        out.kind = vec4<f32>(0.0, g.w, -normalize(at + vec2<f32>(1e-5, 0.0)) * out_of_axis);
    } else if (which == GHOSTS) {
        middle = at * -0.3;
        half_size = vec2<f32>(0.82 * scale);
        light *= 0.16 * look.flare.w * smoothstep(0.08, 0.5, out_of_axis);
        out.kind = vec4<f32>(1.0, 0.0, -normalize(at + vec2<f32>(1e-5, 0.0)));
    } else {
        let reach = clamp(2.4 * whole, 0.05, 1.0);
        half_size = vec2<f32>(0.85 * reach * scale);
        light *= 2.2 * look.flare_look.x;
        out.kind = vec4<f32>(2.0, reach, 0.0, 0.0);
    }
    if (max(light.r, max(light.g, light.b)) < 0.001) { return out; }
    if (which < GHOSTS) { half_size.x *= look.flare_iris.z; }
    let corner = vec2<f32>(f32(v & 1u), f32(v >> 1u)) * 2.0 - 1.0;
    let p = middle + corner * half_size;
    out.pos = vec4<f32>(p.x / aspect, p.y, 0.5, 1.0);
    out.local = corner;
    out.light = light;
    return out;
}

// How far the aperture opens in a direction, 1 at the corners between blades.
fn opening(angle: f32) -> f32 {
    let blades = look.flare_iris.x;
    if (blades < 3.0) { return 1.0; }
    let sector = TAU / blades;
    let t = fract((angle - look.flare_look.w) / sector + 0.5) - 0.5;
    return mix(cos(0.5 * sector) / cos(t * sector), 1.0, look.flare_iris.y);
}

fn disc(x: f32) -> f32 {
    // Out of focus reflections are a little brighter at the rim.
    return (1.0 - smoothstep(0.9, 1.0, x)) * (0.62 + 0.38 * x * x * x * x);
}

fn noise(x: f32, seed: f32) -> f32 {
    let i = floor(x);
    let f = x - i;
    let a = fract(sin((i + seed) * 127.1) * 43758.5453);
    let b = fract(sin((i + 1.0 + seed) * 127.1) * 43758.5453);
    return mix(a, b, f * f * (3.0 - 2.0 * f));
}

@fragment
fn fs_sprite(s: Sprite) -> @location(0) vec4<f32> {
    let r = length(s.local);
    let angle = atan2(-s.local.y, s.local.x); // as in pupil.wgsl, with y down
    if (s.kind.x < 0.5) {
        let x = r * 1.12 / opening(angle);
        // The barrel of the lens cuts reflections far from the axis.
        let q = s.local * 1.12 - s.kind.zw * (0.35 + 0.65 * look.flare_iris.w);
        let barrel = 1.0 - smoothstep(1.0, 1.12, length(q));
        let c = vec3<f32>(disc(x * (1.0 - s.kind.y)), disc(x), disc(x * (1.0 + s.kind.y)));
        return vec4<f32>(s.light * c * barrel, 0.0);
    }
    if (s.kind.x < 1.5) {
        // A thin rainbow, and only the arc across from the source.
        let d = (vec3<f32>(0.9, 0.865, 0.83) - r) / vec3<f32>(0.05, 0.045, 0.05);
        let band = exp(-d * d);
        let side = max(dot(s.local, s.kind.zw) / max(r, 1e-4), 0.0);
        return vec4<f32>(s.light * band * side * side, 0.0);
    }
    // Light bends around the blades, across their edges. An even number of
    // blades gives as many rays, an odd one twice as many.
    let rays = look.flare_look.z;
    let fade = (1.0 - r) * (1.0 - r);
    var star = 0.0;
    if (rays > 0.0) {
        let each = TAU / rays;
        let k = (angle - look.flare_look.w) / each + 0.5;
        let off = (fract(k) - 0.5) * each;
        let long = mix(0.55, 1.0, noise(floor(k) - rays * floor(k / rays), 7.0));
        let along = r / long;
        let wide = 0.0045 / s.kind.y + 0.011 * r;
        let across = r * sin(off);
        star = exp(-across * across / (wide * wide)) * max(1.0 - along, 0.0) * max(1.0 - along, 0.0) / (1.0 + 9.0 * r) * (1.0 - 0.75 * look.flare_iris.y);
    }
    // Dust and scratches add a fur of fine rays.
    let turn = angle / TAU + 0.5;
    let fine = noise(turn * 90.0, 0.0) * noise(turn * 231.0, 3.0) * mix(noise(0.0, 0.0), 1.0, smoothstep(0.0, 0.02, min(turn, 1.0 - turn)));
    let fur = fine * fine * fade * fade * 0.5;
    let core = 0.05 * fade * fade / (0.02 + r * r * 6.0);
    // Red bends further than blue.
    let tint = mix(vec3<f32>(1.0), vec3<f32>(1.25, 0.95, 0.8), smoothstep(0.05, 0.6, r));
    return vec4<f32>(s.light * tint * (star + fur + 0.12 * core), 0.0);
}
