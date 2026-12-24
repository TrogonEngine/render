// A mesh whose vertices follow a baked motion (baked.go). Include it with
// morph.wgsl. The clips are ahead of the steps in morph_deltas, ten words
// each, and a play is two records of morph_active.
struct BakedVertex {
    position: vec3<f32>,
    normal: vec3<f32>,
    tangent: vec3<f32>,
};

fn baked_float(at: u32) -> f32 { return bitcast<f32>(morph_deltas[at]); }

// What gfx.appendBaked packed, times share.
fn baked_vertex(at: u32, low: vec3<f32>, size: vec3<f32>, share: f32) -> BakedVertex {
    let w = vec3<u32>(morph_deltas[at], morph_deltas[at + 1u], morph_deltas[at + 2u]);
    let p = low + size * vec3<f32>(f32(w.x & 0xffffu), f32(w.x >> 16u), f32(w.y & 0xffffu));
    let o = unpack2x16snorm(w.z);
    var n = vec3<f32>(o, 1.0 - abs(o.x) - abs(o.y));
    let fold = max(-n.z, 0.0);
    n = normalize(vec3<f32>(n.xy - select(vec2<f32>(-fold), vec2<f32>(fold), o >= vec2<f32>(0.0)), n.z));
    let s = select(-1.0, 1.0, n.z >= 0.0);
    let a = -1.0 / (s + n.z);
    let b = n.x * n.y * a;
    let turn = f32(w.y >> 16u) * (1.0 / 16384.0);
    let side = select(turn - 3.0, 1.0 - turn, turn < 2.0);
    let axes = normalize(vec2<f32>(side, (1.0 - abs(side)) * select(-1.0, 1.0, turn < 2.0)));
    let t = vec3<f32>(1.0 + s * n.x * n.x * a, s * b, -s * n.x) * axes.x + vec3<f32>(b, s + n.y * n.y * a, -n.y) * axes.y;
    return BakedVertex(p * share, n * share, t * share);
}

// The vertex at a time in a clip, between its two nearest steps.
fn baked_clip(clip: u32, seconds: f32, vertex: u32, share: f32) -> BakedVertex {
    let k = clip * 10u;
    let low = vec3<f32>(baked_float(k), baked_float(k + 1u), baked_float(k + 2u));
    let size = vec3<f32>(baked_float(k + 3u), baked_float(k + 4u), baked_float(k + 5u));
    let steps = morph_deltas[k + 7u] & 0x7fffffffu;
    let loops = (morph_deltas[k + 7u] >> 31u) != 0u;
    let n = f32(steps);
    var at = seconds * baked_float(k + 8u);
    if (loops) { at -= floor(at / n) * n; } else { at = clamp(at, 0.0, n - 1.0); }
    let a = min(u32(at), steps - 1u);
    var b = a + 1u;
    if (b == steps) { b = select(a, 0u, loops); }
    let t = min(at - f32(a), 1.0);
    let first = morph_deltas[k + 6u];
    let stride = morph_deltas[k + 9u];
    var v = baked_vertex(first + (a * stride + vertex) * 3u, low, size, share * (1.0 - t));
    if (b != a && t > 0.0) {
        let w = baked_vertex(first + (b * stride + vertex) * 3u, low, size, share * t);
        v = BakedVertex(v.position + w.position, v.normal + w.normal, v.tangent + w.tangent);
    }
    return v;
}

fn baked(raw: VSIn) -> VSIn {
    let first = raw.morphs >> 5u;
    let play = morph_active[first];
    let next = morph_active[first + 1u];
    let now = morph_active[first - next.address].scale.x;
    let blend = play.scale.z;
    var v = BakedVertex(vec3<f32>(0.0), vec3<f32>(0.0), vec3<f32>(0.0));
    if (blend < 1.0) {
        v = baked_clip(play.address & 0xffffu, play.scale.x + play.scale.y * now, raw.vertex, 1.0 - blend);
    }
    if (blend > 0.0) {
        let w = baked_clip(play.address >> 16u, next.scale.x + next.scale.y * now, raw.vertex, blend);
        v = BakedVertex(v.position + w.position, v.normal + w.normal, v.tangent + w.tangent);
    }
    var out = raw;
    out.pos = v.position;
    let square = dot(v.normal, v.normal);
    if (square > 1e-12) { out.normal = v.normal * inverseSqrt(square); }
    out.tangent = vec4<f32>(v.tangent, raw.tangent.w);
    return out;
}
