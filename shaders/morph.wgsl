// Morph targets (blend shapes), which move vertices before skinning. Each
// target stores only the vertices it moves: a bitmask over blocks of 32
// vertices finds a vertex's deltas, two snorm16 to a word.
struct MorphActive {
    scale: vec3<f32>, // the weight times the largest position, normal and tangent delta
    blocks: u32,      // first block in morph_deltas: a mask, and the deltas before it
    deltas: u32,      // first delta in morph_deltas
    stride: u32,      // words per delta: 3, or 5 with a tangent
};
@group(3) @binding(1) var<storage, read> morph_deltas: array<u32>;
@group(3) @binding(2) var<storage, read> morph_active: array<MorphActive>;

// morph returns the vertex in the instance's shape.
fn morph(raw: VSIn) -> VSIn {
    var pos = raw.pos;
    var normal = raw.normal;
    var tangent = raw.tangent.xyz;
    let first = raw.morphs >> 5u;
    let bit = 1u << (raw.vertex & 31u);
    for (var i = first; i < first + (raw.morphs & 31u); i++) {
        let m = morph_active[i];
        let block = m.blocks + (raw.vertex >> 5u) * 2u;
        let mask = morph_deltas[block];
        if ((mask & bit) == 0u) {
            continue;
        }
        let at = m.deltas + (morph_deltas[block + 1u] + countOneBits(mask & (bit - 1u))) * m.stride;
        let a = unpack2x16snorm(morph_deltas[at]);
        let b = unpack2x16snorm(morph_deltas[at + 1u]);
        let c = unpack2x16snorm(morph_deltas[at + 2u]);
        pos += vec3<f32>(a, b.x) * m.scale.x;
        normal += vec3<f32>(b.y, c) * m.scale.y;
        if (m.stride == 5u) {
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
