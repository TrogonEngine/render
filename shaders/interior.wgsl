// Rooms behind the windows of a flat facade: Joost van Dongen, "Interior
// Mapping: A new technique for rendering realistic buildings", Computer
// Graphics International 2008. The eye's ray goes on through the glass and
// meets the walls of a box, which needs no geometry and no texture. The
// furniture is a few more boxes. Only shaders whose surface graph has an
// interior include this file.
//
// Room space is in metres: x to the right along the tangent, y up and z
// into the building, from the lower left corner of the room's front.

const ROOM_BOXES: u32 = 6u;
const ROOM_REVEAL: f32 = 0.11; // how deep the panes sit in the wall

struct RoomBox {
    lo: vec3<f32>,
    hi: vec3<f32>,
    colour: vec3<f32>,
    look: u32, // 1 holds rows of books, 2 is a screen
};

struct RoomHit {
    distance: f32,
    normal: vec3<f32>,
    colour: vec3<f32>,
    look: u32,
};

struct Interior {
    glass: f32,          // the share of the pixel that is a pane
    bars: f32,           // ... a window frame
    reveal: f32,         // ... the side of the hole in the wall
    side: vec3<f32>,     // the normal there, in room space
    radiance: vec3<f32>, // what shows through the glass
    tilt: vec2<f32>,     // no two panes lie quite flat
};

fn room_hash(x: u32) -> u32 {
    let s = x * 747796405u + 2891336453u;
    let w = ((s >> ((s >> 28u) + 4u)) ^ s) * 277803737u;
    return (w >> 22u) ^ w;
}

// Two bits and more of a room's number for each question about it.
fn room_random(room: u32, question: u32) -> f32 {
    return f32(room_hash(room + question * 7919u) >> 8u) * (1.0 / 16777216.0);
}

// The share of a pixel of width w around x that lies in [lo, hi].
fn room_span(x: f32, lo: f32, hi: f32, w: f32) -> f32 {
    return clamp((min(x + 0.5 * w, hi) - max(x - 0.5 * w, lo)) / w, 0.0, 1.0);
}

fn room_paint(room: u32, question: u32, strength: f32, tone: f32) -> vec3<f32> {
    let hue = room_random(room, question);
    let c = 0.5 + 0.5 * cos(6.2831853 * (hue + vec3<f32>(0.0, 0.33, 0.67)));
    return mix(vec3<f32>(1.0), c, strength) * tone;
}

// The furniture of one of four kinds of room: living room, bedroom, study
// and kitchen.
fn room_box(room: u32, i: u32) -> RoomBox {
    let s = ROOM_SIZE;
    let kind = room_hash(room + 11u) & 3u;
    let wood = mix(vec3<f32>(0.42, 0.25, 0.13), vec3<f32>(0.70, 0.56, 0.40), room_random(room, 12u));
    let cloth = room_paint(room, 13u, 0.55, 0.55);
    let d = s.z;
    var b = RoomBox(vec3<f32>(0.0), vec3<f32>(-1.0), wood, 0u);
    if (kind == 0u) {
        let x = 0.35;
        let far = min(x + 2.1, s.x - 0.3);
        switch i {
            case 0u: { b = RoomBox(vec3<f32>(x, 0.08, d - 1.05), vec3<f32>(far, 0.42, d - 0.12), cloth, 0u); }
            case 1u: { b = RoomBox(vec3<f32>(x, 0.42, d - 0.35), vec3<f32>(far, 0.85, d - 0.12), cloth * 0.9, 0u); }
            case 2u: { b = RoomBox(vec3<f32>(x + 0.4, 0.30, d - 2.0), vec3<f32>(far - 0.4, 0.36, d - 1.4), wood, 0u); }
            case 3u: { b = RoomBox(vec3<f32>(s.x - 0.34, 0.0, d * 0.35), vec3<f32>(s.x, 1.9, d * 0.35 + 1.3), wood * 0.8, 1u); }
            case 4u: { b = RoomBox(vec3<f32>(x - 0.28, 0.0, d - 0.42), vec3<f32>(x - 0.05, 1.35, d - 0.2), vec3<f32>(0.85, 0.8, 0.7), 0u); }
            default: {}
        }
    } else if (kind == 1u) {
        let wide = min(1.7, s.x - 1.2);
        switch i {
            case 0u: { b = RoomBox(vec3<f32>(0.3, 0.12, d - 2.15), vec3<f32>(0.3 + wide, 0.50, d - 0.1), cloth, 0u); }
            case 1u: { b = RoomBox(vec3<f32>(0.2, 0.0, d - 0.1), vec3<f32>(0.4 + wide, 1.05, d), wood, 0u); }
            case 2u: { b = RoomBox(vec3<f32>(0.42, 0.50, d - 0.62), vec3<f32>(0.18 + wide, 0.62, d - 0.18), vec3<f32>(0.88), 0u); }
            case 3u: { b = RoomBox(vec3<f32>(s.x - 0.6, 0.0, d * 0.4), vec3<f32>(s.x, 2.15, d * 0.4 + 1.5), wood * 0.9, 0u); }
            case 4u: { b = RoomBox(vec3<f32>(0.42 + wide, 0.0, d - 0.5), vec3<f32>(0.85 + wide, 0.5, d - 0.08), wood, 0u); }
            default: {}
        }
    } else if (kind == 2u) {
        let x = s.x * 0.5 - 0.8;
        switch i {
            case 0u: { b = RoomBox(vec3<f32>(x, 0.70, 0.95), vec3<f32>(x + 1.6, 0.75, 1.7), wood, 0u); }
            case 1u: { b = RoomBox(vec3<f32>(x + 1.15, 0.0, 1.0), vec3<f32>(x + 1.55, 0.70, 1.65), wood * 0.8, 0u); }
            case 2u: { b = RoomBox(vec3<f32>(x + 0.4, 0.86, 1.08), vec3<f32>(x + 1.0, 1.22, 1.12), vec3<f32>(0.03), 2u); }
            case 3u: { b = RoomBox(vec3<f32>(0.1, 0.0, d - 0.35), vec3<f32>(s.x * 0.62, 2.2, d), wood * 0.7, 1u); }
            case 4u: { b = RoomBox(vec3<f32>(x + 0.45, 0.45, 2.1), vec3<f32>(x + 0.95, 1.1, 2.2), vec3<f32>(0.08, 0.08, 0.09), 0u); }
            default: {}
        }
    } else {
        let x = s.x * 0.5 - 0.65;
        let front = mix(vec3<f32>(0.85), cloth, 0.6);
        switch i {
            case 0u: { b = RoomBox(vec3<f32>(0.75, 0.0, d - 0.62), vec3<f32>(s.x, 0.9, d), front, 0u); }
            case 1u: { b = RoomBox(vec3<f32>(0.75, 1.5, d - 0.36), vec3<f32>(s.x, 2.2, d), front, 0u); }
            case 2u: { b = RoomBox(vec3<f32>(0.0, 0.0, d - 0.7), vec3<f32>(0.7, 1.95, d), vec3<f32>(0.8, 0.82, 0.84), 0u); }
            case 3u: { b = RoomBox(vec3<f32>(x, 0.71, d - 2.5), vec3<f32>(x + 1.3, 0.76, d - 1.7), wood, 0u); }
            case 4u: { b = RoomBox(vec3<f32>(x + 0.55, 0.0, d - 2.2), vec3<f32>(x + 0.75, 0.71, d - 2.0), wood * 0.7, 0u); }
            default: {}
        }
    }
    if ((room_hash(room + 17u) & 1u) == 1u) {
        let lo = s.x - b.hi.x;
        b.hi.x = s.x - b.lo.x;
        b.lo.x = lo;
    }
    b.lo.z = max(b.lo.z, 0.35);
    return b;
}

// The lamp hangs from the middle of the ceiling.
fn room_lamp() -> RoomBox {
    let c = vec3<f32>(0.5 * ROOM_SIZE.x, ROOM_SIZE.y - 0.42, 0.55 * ROOM_SIZE.z);
    return RoomBox(c - vec3<f32>(0.19, 0.12, 0.19), c + vec3<f32>(0.19, 0.12, 0.19), vec3<f32>(1.0), 3u);
}

fn room_enter(p: vec3<f32>, inverse: vec3<f32>, b: RoomBox, hit: ptr<function, RoomHit>) {
    let a = (b.lo - p) * inverse;
    let c = (b.hi - p) * inverse;
    let near = min(a, c);
    let far = max(a, c);
    let t = max(max(near.x, near.y), near.z);
    if (t <= 0.0 || t >= min(min(far.x, far.y), far.z) || t >= (*hit).distance) { return; }
    (*hit).distance = t;
    (*hit).normal = -sign(inverse) * select(vec3<f32>(0.0), vec3<f32>(1.0), near == vec3<f32>(t));
    (*hit).colour = b.colour;
    (*hit).look = b.look;
}

// interior_view looks through the facade at the coordinates uv, in rooms.
// eye and sun are directions from the wall, in room space but with z out of
// the building. sky is the light that falls on the facade, open_sky that on
// the ground, and pixel the width of a pixel in uv.
fn interior_view(uv: vec2<f32>, pixel: vec2<f32>, eye: vec3<f32>, sun: vec3<f32>, sun_light: vec3<f32>, sky: vec3<f32>, open_sky: vec3<f32>, building: u32, sunny: ptr<function, vec3<f32>>) -> Interior {
    var out: Interior;
    let s = ROOM_SIZE;
    let q = vec2<f32>(uv.x, -uv.y);
    let cell = vec2<i32>(floor(q));
    let f = q - floor(q);
    let room = room_hash(bitcast<u32>(cell.x) + room_hash(bitcast<u32>(cell.y) + room_hash(building + ROOM_SEED)));
    let wide = max(pixel, vec2<f32>(1e-5));
    let start = vec3<f32>(f * s.xy, 0.0);
    let ray = vec3<f32>(-eye.xy, max(eye.z, 0.02));

    // The hole in the wall, and the glass at the end of it.
    let hole = room_span(f.x, ROOM_WINDOW.x, ROOM_WINDOW.z, wide.x) * room_span(f.y, ROOM_WINDOW.y, ROOM_WINDOW.w, wide.y);
    if (hole <= 0.0) { return out; }
    let at = start + ray * (ROOM_REVEAL / ray.z);
    let g = at.xy / s.xy;
    let seen = room_span(g.x, ROOM_WINDOW.x, ROOM_WINDOW.z, wide.x) * room_span(g.y, ROOM_WINDOW.y, ROOM_WINDOW.w, wide.y);
    out.reveal = hole * (1.0 - seen);
    let over = max(vec2<f32>(ROOM_WINDOW.xy) - g, g - vec2<f32>(ROOM_WINDOW.zw)) * s.xy / max(abs(ray.xy), vec2<f32>(1e-4));
    out.side = select(vec3<f32>(0.0, -sign(ray.y), 0.0), vec3<f32>(-sign(ray.x), 0.0, 0.0), over.x > over.y);
    let part = (g - ROOM_WINDOW.xy) / (ROOM_WINDOW.zw - ROOM_WINDOW.xy) * ROOM_PANES;
    let metres = s.xy * (ROOM_WINDOW.zw - ROOM_WINDOW.xy) / ROOM_PANES;
    let line = abs(part - floor(part + vec2<f32>(0.5)));
    let edge = wide * s.xy / metres;
    let bar = clamp((vec2<f32>(0.035) / metres - line) / edge + vec2<f32>(0.5), vec2<f32>(0.0), vec2<f32>(1.0));
    let bars = max(bar.x, bar.y);
    out.bars = hole * seen * bars;
    out.glass = hole * seen * (1.0 - bars);
    let pane = room_hash(room + u32(i32(floor(part.x)) + 8 * i32(floor(part.y))) + 5u);
    out.tilt = (vec2<f32>(f32(pane & 1023u), f32((pane >> 10u) & 1023u)) / 1023.0 - 0.5) * 0.014
        + 0.002 * sin(at.yx * vec2<f32>(5.1, 3.7) + f32(pane & 7u));
    if (out.glass <= 0.0) { return out; }

    // Lamps go on one by one as the sky darkens.
    let day = smoothstep(0.02, 0.45, dot(open_sky, vec3<f32>(0.2126, 0.7152, 0.0722)));
    let share = mix(ROOM_LIT.x, ROOM_LIT.y, day);
    let far = smoothstep(0.35, 1.2, max(wide.x, wide.y)); // rooms merge
    let lamp_on = mix(clamp((share * 1.025 - room_random(room, 1u)) * 40.0, 0.0, 1.0), share, far);
    let warm = room_random(room, 2u);
    let lamp_colour = mix(vec3<f32>(1.0, 0.60, 0.30), vec3<f32>(0.92, 0.95, 1.0), smoothstep(0.72, 0.78, warm)) * (0.55 + 0.45 * room_random(room, 3u));
    let lamp = lamp_colour * (ROOM_GLOW * lamp_on);

    // The walls.
    let inverse = 1.0 / select(ray, vec3<f32>(1e-5), abs(ray) < vec3<f32>(1e-5));
    let ends = (select(vec3<f32>(0.0), s, ray > vec3<f32>(0.0)) - at) * inverse;
    var hit: RoomHit;
    hit.distance = min(min(ends.x, ends.y), ends.z);
    let wall = mix(vec3<f32>(0.80, 0.77, 0.72), room_paint(room, 4u, 0.32, 0.85), room_random(room, 5u));
    hit.colour = wall;
    if (hit.distance == ends.x) {
        hit.normal = vec3<f32>(-sign(ray.x), 0.0, 0.0);
    } else if (hit.distance == ends.z) {
        hit.normal = vec3<f32>(0.0, 0.0, -1.0);
    } else {
        hit.normal = vec3<f32>(0.0, -sign(ray.y), 0.0);
        hit.colour = select(vec3<f32>(0.86), mix(vec3<f32>(0.36, 0.22, 0.13), vec3<f32>(0.62, 0.52, 0.42), room_random(room, 6u)), ray.y < 0.0);
    }
    for (var i = 0u; i < ROOM_BOXES; i++) {
        room_enter(at, inverse, room_box(room, i), &hit);
    }
    room_enter(at, inverse, room_lamp(), &hit);
    let p = at + ray * hit.distance;
    // A pixel at the hit, in metres, for patterns finer than that.
    let blur = max(wide.x * s.x, wide.y * s.y) * (1.0 + 0.4 * hit.distance);

    var glow = vec3<f32>(0.0);
    if (hit.look == 3u) {
        glow = lamp_colour * (ROOM_GLOW * 2.2 * lamp_on);
        hit.colour = vec3<f32>(0.8);
    } else if (hit.look == 2u && hit.normal.z > 0.5) {
        glow = vec3<f32>(0.25, 0.45, 0.8) * (ROOM_GLOW * 0.6 * lamp_on);
    } else if (hit.look == 1u && abs(hit.normal.y) < 0.5) {
        let along = select(p.x, p.z, abs(hit.normal.x) > 0.5);
        let row = p.y / 0.36;
        let book = vec2<i32>(vec2<f32>(along / 0.045, row));
        let which = room_hash(room + bitcast<u32>(book.x) * 131u + bitcast<u32>(book.y) * 17u);
        let high = 0.55 + 0.35 * f32(which & 255u) / 255.0;
        let spine = room_paint(which, 1u, 0.7, 0.2 + 0.4 * f32((which >> 8u) & 255u) / 255.0);
        let books = select(vec3<f32>(0.05), spine, fract(row) > 0.07 && fract(row) < high);
        let shelf = select(books, hit.colour, fract(row) <= 0.07);
        hit.colour = mix(shelf, vec3<f32>(0.18, 0.14, 0.11), smoothstep(0.02, 0.07, blur));
    } else if (hit.look == 0u && hit.normal.z < -0.5 && p.z > s.z - 0.001) {
        // A door and a picture on the back wall.
        let door = s.x * mix(0.08, 0.92 - 0.85 / s.x, room_random(room, 7u));
        let leaf = room_span(p.x, door, door + 0.85, blur) * room_span(p.y, -1.0, 2.05, blur);
        hit.colour = mix(hit.colour, wall * vec3<f32>(0.62, 0.55, 0.48), leaf);
        let art = s.x * mix(0.2, 0.7, room_random(room, 8u));
        let frame_part = room_span(p.x, art, art + 0.75, blur) * room_span(p.y, 1.3, 1.85, blur) * (1.0 - leaf);
        let canvas = room_span(p.x, art + 0.06, art + 0.69, blur) * room_span(p.y, 1.36, 1.79, blur);
        let paint = mix(room_paint(room, 9u, 0.8, 0.6), room_paint(room, 10u, 0.8, 0.35), smoothstep(1.5, 1.62, p.y + 0.05 * sin(p.x * 14.0)));
        hit.colour = mix(hit.colour, mix(vec3<f32>(0.12, 0.09, 0.07), paint, canvas), frame_part);
    } else if (hit.look == 0u && hit.normal.y > 0.5 && p.y < 0.001) {
        // Floorboards and a rug.
        let board = abs(fract(p.x / 0.14) - 0.5) * 0.14;
        hit.colour *= 1.0 - 0.35 * clamp((0.004 - (0.07 - board)) / blur + 0.5, 0.0, 1.0) * smoothstep(0.05, 0.02, blur);
        let rug = room_span(p.x, 0.22 * s.x, 0.78 * s.x, blur) * room_span(p.z, 0.32 * s.z, 0.78 * s.z, blur);
        hit.colour = mix(hit.colour, room_paint(room, 14u, 0.5, 0.42), rug * step(0.35, room_random(room, 15u)));
    }

    // Corners and the floor beside the furniture are darker.
    let gap = min(p, s - p) + abs(hit.normal) * 9.0;
    var shade = (1.0 - 0.38 * exp(-gap.x * 4.5)) * (1.0 - 0.38 * exp(-gap.y * 4.5)) * (1.0 - 0.38 * exp(-max(gap.z, 0.0) * 4.5));
    if (hit.normal.y > 0.5 && p.y < 0.001) {
        for (var i = 0u; i < ROOM_BOXES; i++) {
            let b = room_box(room, i);
            if (b.hi.x <= b.lo.x) { continue; }
            let away = length(max(max(b.lo.xz - p.xz, p.xz - b.hi.xz), vec2<f32>(0.0)));
            shade *= 1.0 - 0.45 * exp(-away * 6.0) * smoothstep(1.2, 0.2, b.lo.y);
        }
    }
    let bulb = vec3<f32>(0.5 * s.x, s.y - 0.55, 0.55 * s.z) - p;
    let reach = dot(bulb, bulb);
    let faces = 0.45 + 0.55 * max(dot(hit.normal, bulb) / sqrt(max(reach, 1e-4)), 0.0);
    var light = lamp * (faces * 3.2 / (1.6 + reach));
    // Skylight fades with the angle under which the window shows.
    let opening = (ROOM_WINDOW.zw - ROOM_WINDOW.xy) * s.xy;
    let area = opening.x * opening.y;
    light += sky * (area / (area + 2.2 * p.z * p.z + 0.6) * (0.55 - 0.3 * hit.normal.z * step(hit.normal.z, 0.0) - 0.15 * hit.normal.y));
    // The sun draws the window on the floor and the walls.
    if (sun.z > 0.02 && any(sun_light > vec3<f32>(0.0))) {
        let to = vec3<f32>(sun.xy, -sun.z);
        let back = (p.xy + sun.xy * (p.z / sun.z)) / s.xy;
        let soft = vec2<f32>(0.01 + 0.012 * p.z) / s.xy;
        let patch_xy = clamp((back - ROOM_WINDOW.xy) / soft, vec2<f32>(0.0), vec2<f32>(1.0)) * clamp((ROOM_WINDOW.zw - back) / soft, vec2<f32>(0.0), vec2<f32>(1.0));
        let split = abs((back - ROOM_WINDOW.xy) / (ROOM_WINDOW.zw - ROOM_WINDOW.xy) * ROOM_PANES);
        let shadow_bar = smoothstep(vec2<f32>(0.03), vec2<f32>(0.05), abs(split - floor(split + 0.5)) * metres);
        *sunny = sun_light * hit.colour * (max(dot(hit.normal, to), 0.0) * patch_xy.x * patch_xy.y * shadow_bar.x * shadow_bar.y);
    }
    var radiance = hit.colour * light * shade + glow;

    // Curtains hang just behind the glass: a pair, or a roller blind.
    if (room_random(room, 20u) < ROOM_CURTAINS) {
        let c = at + ray * (0.09 / ray.z);
        let w = (c.xy / s.xy - ROOM_WINDOW.xy) / (ROOM_WINDOW.zw - ROOM_WINDOW.xy);
        let closed = room_random(room, 21u);
        let blind = room_random(room, 22u) < 0.3;
        let soft = wide * s.xy / opening + vec2<f32>(0.002);
        var cover = 0.0;
        var fold = 1.0;
        if (blind) {
            cover = clamp((w.y - (1.0 - 0.15 - 0.8 * closed)) / soft.y + 0.5, 0.0, 1.0);
        } else {
            let drawn = select(0.12 + 0.2 * closed, 0.51, closed > 0.72);
            let waist = drawn + 0.012 * sin(w.y * 7.0 + f32(room & 7u));
            cover = clamp((waist - min(w.x, 1.0 - w.x)) / soft.x + 0.5, 0.0, 1.0);
            fold = 1.0 + 0.28 * sin(c.x * 48.0 + 1.3 * sin(c.x * 17.0)) * smoothstep(0.08, 0.03, blur);
        }
        let stuff = mix(vec3<f32>(0.82, 0.78, 0.70), room_paint(room, 23u, 0.6, 0.6), room_random(room, 24u));
        let lit = stuff * fold * (lamp * 0.34 + sky * 0.42);
        radiance = mix(radiance, lit, cover);
        *sunny = mix(*sunny, stuff * fold * sun_light * (max(sun.z, 0.0) * 0.6), cover);
    }
    // Rooms too small to see, on average.
    let plain = wall * (lamp * 0.5 + sky * 0.12);
    out.radiance = mix(radiance, plain, far);
    *sunny *= 1.0 - far;
    return out;
}
