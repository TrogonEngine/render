// Morph targets move vertices before skinning. Two snorm16 components
// share a word. The low two address bits encode the target format:
// 0 dense positions, 1 sparse positions, 2 with normals, 3 with tangents.
struct MorphActive {
    scale: vec3<f32>, // weight times the largest position, normal and tangent delta
    address: u32,     // tagged word offset into morph_deltas
};
@group(3) @binding(1) var<storage, read> morph_deltas: array<u32>;
@group(3) @binding(2) var<storage, read> morph_active: array<MorphActive>;

#include "baked.wgsl"

// morph returns the vertex in the instance's shape. A count that no
// instance can have marks a baked motion.
fn morph(raw: VSIn) -> VSIn {
    if ((raw.morphs & 31u) == 31u) { return baked(raw); }
    var pos = raw.pos;
    var normal = raw.normal;
    var tangent = raw.tangent.xyz;
    let first = raw.morphs >> 5u;
    let bit = 1u << (raw.vertex & 31u);
    for (var i = first; i < first + (raw.morphs & 31u); i++) {
        let m = morph_active[i];
        let kind = m.address & 3u;
        let base = m.address & 0xfffffffcu;
        var at = base + raw.vertex * 2u;
        if (kind != 0u) {
            let block = base + (raw.vertex >> 5u) * 2u;
            let mask = morph_deltas[block];
            if ((mask & bit) == 0u) {
                continue;
            }
            let stride = select(kind + 1u, 5u, kind == 3u);
            at = morph_deltas[block + 1u] + countOneBits(mask & (bit - 1u)) * stride;
        }
        let a = unpack2x16snorm(morph_deltas[at]);
        let b = unpack2x16snorm(morph_deltas[at + 1u]);
        pos += vec3<f32>(a, b.x) * m.scale.x;
        if (kind >= 2u) {
            let c = unpack2x16snorm(morph_deltas[at + 2u]);
            normal += vec3<f32>(b.y, c) * m.scale.y;
        }
        if (kind == 3u) {
            let d = unpack2x16snorm(morph_deltas[at + 3u]);
            let e = unpack2x16snorm(morph_deltas[at + 4u]);
            tangent += vec3<f32>(d, e.x) * m.scale.z;
        }
    }
    var out = raw;
    out.pos = pos;
    let square = dot(normal, normal);
    if (square > 1e-12) {
        out.normal = normal * inverseSqrt(square);
    }
    out.tangent = vec4<f32>(tangent, raw.tangent.w);
    return out;
}
