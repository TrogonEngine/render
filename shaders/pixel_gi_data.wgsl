// The working memory of per-pixel indirect light: 64 header words
// (pixel_gi.go writes them), then six arrays with a record for each cell
// of the half-resolution grid. Includers define pg_word, which reads it.
//
//	0, 4:   two scratch arrays of light records (4 words)
//	8, 12:  this frame's and the last frame's accumulated light (4 words)
//	16, 18: this frame's and the last frame's surfaces (2 words)
const PG_HEADER: u32 = 64u;
const PG_A: u32 = 0u;
const PG_B: u32 = 4u;

// Light at a surface, over a cosine lobe around its normal: luminance and
// its first moment over direction, chroma, and one value of the stage
// (the variance of the luminance, or the number of frames accumulated).
struct PgLight {
    moment: vec4<f32>, // xyz luminance times direction, w luminance
    chroma: vec2<f32>,
    extra: f32,
};

// The view distance (0: no surface) and world normal of a cell.
struct PgSurface {
    z: f32,
    n: vec3<f32>,
};

fn pg_cells() -> vec2<i32> { return vec2<i32>(i32(pg_word(0u)), i32(pg_word(1u))); }
fn pg_old_cells() -> vec2<i32> { return vec2<i32>(i32(pg_word(2u)), i32(pg_word(3u))); }
fn pg_has_history() -> bool { return pg_word(5u) != 0u; }
fn pg_history(old: bool) -> u32 { return 8u + 4u * select(pg_word(6u), 1u - pg_word(6u), old); }
fn pg_surfaces(old: bool) -> u32 { return 16u + 2u * select(pg_word(6u), 1u - pg_word(6u), old); }

fn pg_at(section: u32, words: u32, cell: vec2<i32>, width: i32) -> u32 {
    return PG_HEADER + pg_word(7u) * section + u32(cell.y * width + cell.x) * words;
}

fn pg_float(i: u32) -> f32 { return bitcast<f32>(pg_word(i)); }
fn pg_row(i: u32) -> vec4<f32> { return vec4<f32>(pg_float(i), pg_float(i + 1u), pg_float(i + 2u), pg_float(i + 3u)); }

fn pg_light(i: u32) -> PgLight {
    return PgLight(vec4<f32>(unpack2x16float(pg_word(i)), unpack2x16float(pg_word(i + 1u))),
        unpack2x16float(pg_word(i + 2u)), pg_float(i + 3u));
}

fn pg_encode(l: PgLight) -> vec4<u32> {
    let top = vec4<f32>(60000.0);
    let m = clamp(l.moment, -top, top);
    return vec4<u32>(pack2x16float(m.xy), pack2x16float(m.zw), pack2x16float(clamp(l.chroma, -top.xy, top.xy)), bitcast<u32>(l.extra));
}

fn pg_surface(i: u32) -> PgSurface {
    let z = pg_float(i);
    let e = unpack2x16snorm(pg_word(i + 1u));
    var n = vec3<f32>(e, 1.0 - abs(e.x) - abs(e.y));
    if (n.z < 0.0) {
        n = vec3<f32>((1.0 - abs(n.yx)) * select(vec2<f32>(-1.0), vec2<f32>(1.0), n.xy >= vec2<f32>(0.0)), n.z);
    }
    return PgSurface(z, normalize(n));
}

fn pg_encode_normal(n: vec3<f32>) -> u32 {
    let v = n / (abs(n.x) + abs(n.y) + abs(n.z));
    let folded = (1.0 - abs(v.yx)) * select(vec2<f32>(-1.0), vec2<f32>(1.0), v.xy >= vec2<f32>(0.0));
    return pack2x16snorm(select(v.xy, folded, v.z < 0.0));
}

// Reversible luminance and chroma. The luminance is the green-weighted sum.
fn pg_split(c: vec3<f32>) -> vec3<f32> {
    return vec3<f32>(dot(c, vec3<f32>(0.25, 0.5, 0.25)), 0.5 * (c.r - c.b), dot(c, vec3<f32>(-0.25, 0.5, -0.25)));
}

fn pg_color(l: PgLight) -> vec3<f32> {
    let t = l.moment.w - l.chroma.y;
    return max(vec3<f32>(t + l.chroma.x, l.moment.w + l.chroma.y, t - l.chroma.x), vec3<f32>(0.0));
}

// The pixel a cell's rays start from: the top left of its 2x2 block.
fn pg_pixel(cell: vec2<i32>) -> vec2<i32> {
    return min(cell * 2, vec2<i32>(frame.viewport.xy) - vec2<i32>(1));
}

// Where p was in the last frame, in its pixels, and its view distance.
// z is 0 when it was behind the camera or outside the picture.
fn pg_reproject(p: vec3<f32>) -> vec3<f32> {
    let at = vec4<f32>(p, 1.0);
    let clip = vec4<f32>(dot(pg_row(16u), at), dot(pg_row(20u), at), dot(pg_row(24u), at), dot(pg_row(28u), at));
    if (clip.w <= 0.0) { return vec3<f32>(0.0); }
    let ndc = clip.xy / clip.w;
    if (any(abs(ndc) >= vec2<f32>(1.0))) { return vec3<f32>(0.0); }
    let size = vec2<f32>(pg_float(8u), pg_float(9u));
    return vec3<f32>((ndc * vec2<f32>(0.5, -0.5) + 0.5) * size, max(0.0, -dot(pg_row(32u), at)));
}
