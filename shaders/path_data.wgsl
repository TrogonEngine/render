// The working memory of traced lighting (path_trace.go): a header, the area
// light table, the light picker, then arrays with a record for each pixel.
// Includers define path_word, which reads it.
//
//	0, 4:   two scratch arrays of light (4 words)
//	8, 14:  this frame's and the last frame's accumulated light (6 words)
//	20, 23: this frame's and the last frame's surfaces (3 words)
//	26, 28: this frame's and the last frame's light reservoirs (2 words)
const PATH_LTC: u32 = 96u;
const PATH_LIGHTS: u32 = 12384u;
const PATH_PIXELS: u32 = 28768u;
const PATH_A: u32 = 0u;
const PATH_B: u32 = 4u;

const PATH_FULL: u32 = 1u;
const PATH_REUSE: u32 = 2u;
const PATH_DISPERSION: u32 = 4u;
const PATH_CAUSTICS: u32 = 8u; // words 36 to 43 and 72 to 95 list the lights and casters
const PATH_MOVED: u32 = 16u;

const PATH_OPAQUE: u32 = 1u;
const PATH_GLASS: u32 = 2u;

// Light split by what reflects it, without the surface's own colour, and
// two values of the stage: hit distance, variances or second moments.
struct PathLight {
    diffuse: vec3<f32>,
    specular: vec3<f32>,
    extra: vec2<f32>,
};

// A surface as later frames need it: enough to weigh lights again there.
struct PathSurface {
    z: f32, // view distance, 0 for none
    n: vec3<f32>,
    diffuse: f32,
    f0: f32,
    rough: f32,
    kind: u32,
};

fn path_float(i: u32) -> f32 { return bitcast<f32>(path_word(i)); }
fn path_vec3(i: u32) -> vec3<f32> { return vec3<f32>(path_float(i), path_float(i + 1u), path_float(i + 2u)); }
fn path_row(i: u32) -> vec4<f32> { return vec4<f32>(path_vec3(i), path_float(i + 3u)); }
fn path_size() -> vec2<i32> { return vec2<i32>(i32(path_word(0u)), i32(path_word(1u))); }
fn path_old_size() -> vec2<i32> { return vec2<i32>(i32(path_word(2u)), i32(path_word(3u))); }
fn path_turn() -> u32 { return path_word(4u); }
fn path_has_history() -> bool { return path_word(5u) != 0u; }
fn path_flag(bit: u32) -> bool { return (path_word(8u) & bit) != 0u; }
fn path_bank(old: bool) -> u32 { return select(path_word(6u), 1u - path_word(6u), old); }
fn path_history(old: bool) -> u32 { return 8u + 6u * path_bank(old); }
fn path_surfaces(old: bool) -> u32 { return 20u + 3u * path_bank(old); }
fn path_reservoirs(old: bool) -> u32 { return 26u + 2u * path_bank(old); }

// Pixels are addressed by the allocated width, which both frames share.
fn path_at(section: u32, words: u32, px: vec2<i32>) -> u32 {
    return PATH_PIXELS + path_word(7u) * section + (u32(px.y) * path_word(10u) + u32(px.x)) * words;
}

fn path_light(i: u32) -> PathLight {
    let a = unpack2x16float(path_word(i));
    let b = unpack2x16float(path_word(i + 1u));
    let c = unpack2x16float(path_word(i + 2u));
    return PathLight(vec3<f32>(a, b.x), vec3<f32>(b.y, c), unpack2x16float(path_word(i + 3u)));
}

fn path_encode(l: PathLight) -> vec4<u32> {
    let top = vec3<f32>(60000.0);
    let d = clamp(l.diffuse, -top, top);
    let s = clamp(l.specular, -top, top);
    return vec4<u32>(pack2x16float(d.xy), pack2x16float(vec2<f32>(d.z, s.x)), pack2x16float(s.yz), pack2x16float(clamp(l.extra, -top.xy, top.xy)));
}

fn path_surface(i: u32) -> PathSurface {
    let z = path_float(i);
    let e = unpack2x16snorm(path_word(i + 1u));
    var n = vec3<f32>(e, 1.0 - abs(e.x) - abs(e.y));
    if (n.z < 0.0) {
        n = vec3<f32>((1.0 - abs(n.yx)) * select(vec2<f32>(-1.0), vec2<f32>(1.0), n.xy >= vec2<f32>(0.0)), n.z);
    }
    let m = path_word(i + 2u);
    let u = unpack4x8unorm(m);
    return PathSurface(z, normalize(n), u.x * u.x, u.y * u.y, u.z, m >> 24u);
}

fn path_encode_normal(n: vec3<f32>) -> u32 {
    let v = n / (abs(n.x) + abs(n.y) + abs(n.z));
    let folded = (1.0 - abs(v.yx)) * select(vec2<f32>(-1.0), vec2<f32>(1.0), v.xy >= vec2<f32>(0.0));
    return pack2x16snorm(select(v.xy, folded, v.z < 0.0));
}

fn path_encode_material(diffuse: f32, f0: f32, rough: f32, kind: u32) -> u32 {
    return (pack4x8unorm(vec4<f32>(sqrt(diffuse), sqrt(f0), rough, 0.0)) & 0x00ffffffu) | (kind << 24u);
}

// The eye, and the ray through a pixel's centre with a view distance of 1.
// Both belong to this frame's camera or the last one's.
fn path_eye(old: bool) -> vec3<f32> { return path_vec3(select(48u, 60u, old)); }

fn path_ray(px: vec2<f32>, old: bool) -> vec3<f32> {
    let at = select(48u, 60u, old);
    let size = vec2<f32>(select(path_size(), path_old_size(), old));
    let ndc = (px + 0.5) / size * vec2<f32>(2.0, -2.0) + vec2<f32>(-1.0, 1.0);
    return path_vec3(at + 9u) + ndc.x * path_vec3(at + 3u) + ndc.y * path_vec3(at + 6u);
}

fn path_position(px: vec2<i32>, z: f32, old: bool) -> vec3<f32> {
    return path_eye(old) + path_ray(vec2<f32>(px), old) * z;
}

// Where p was in the last frame, in its pixels, and its view distance.
// z is 0 when it was behind the camera or outside the picture.
fn path_reproject(p: vec3<f32>) -> vec3<f32> {
    let at = vec4<f32>(p, 1.0);
    let clip = vec4<f32>(dot(path_row(16u), at), dot(path_row(20u), at), dot(path_row(24u), at), dot(path_row(28u), at));
    if (clip.w <= 0.0) { return vec3<f32>(0.0); }
    let ndc = clip.xy / clip.w;
    if (any(abs(ndc) >= vec2<f32>(1.0))) { return vec3<f32>(0.0); }
    return vec3<f32>((ndc * vec2<f32>(0.5, -0.5) + 0.5) * vec2<f32>(path_old_size()), max(0.0, -dot(path_row(32u), at)));
}

// Two directions belong to one surface if a plane through the first point
// also holds the second, within what depth precision and curvature allow.
fn path_same(a: PathSurface, b: PathSurface, pa: vec3<f32>, pb: vec3<f32>) -> bool {
    return a.kind == b.kind && dot(a.n, b.n) > 0.85 && abs(dot(a.n, pb - pa)) < 0.004 * a.z + 0.002;
}

// Two random numbers for use k of a pixel in this frame. PCG3D (Jarzynski
// and Olano 2020, Hash Functions for GPU Rendering): reused samples are
// compared across pixels and frames, so no pattern may link those.
fn path_random(px: vec2<u32>, k: u32) -> vec2<f32> {
    var v = vec3<u32>(px, k + path_turn() * 65536u) * 1664525u + 1013904223u;
    v.x += v.y * v.z;
    v.y += v.z * v.x;
    v.z += v.x * v.y;
    v = v ^ (v >> vec3<u32>(16u));
    v.x += v.y * v.z;
    v.y += v.z * v.x;
    return vec2<f32>(v.xy >> vec2<u32>(8u)) / 16777216.0;
}
