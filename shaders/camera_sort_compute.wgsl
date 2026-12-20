#include "types.wgsl"

// The same buffers as the opaque camera pass. An ordered batch needs
// the full view matrix to match transparent depth, even for orthographic
// projection. Binding zero therefore covers the entire Frame.
@group(0) @binding(0) var<uniform> sort_frame: Frame;
@group(0) @binding(1) var<storage, read> sort_blocks: array<CasterBlock>;
@group(0) @binding(2) var<storage, read> sort_bounds: array<vec4<f32>>;
@group(0) @binding(3) var<storage, read> sort_source: array<u32>;
@group(0) @binding(4) var<storage, read_write> sort_output: array<u32>;
@group(0) @binding(5) var<storage, read_write> sort_args: array<atomic<u32>>;

// One workgroup sorts one homogeneous translucent batch. Keys contain
// ascending view Z (back to front), packet index for ties and source slot.
// Rejected instances and padding share a sentinel that sorts last.
var<workgroup> sort_keys: array<vec4<u32>, 1024>;

fn sort_outside(p: vec4<f32>, s: vec4<f32>) -> bool {
    return dot(p.xyz, s.xyz) + p.w < -s.w * length(p.xyz);
}

fn sort_less(a: vec4<u32>, b: vec4<u32>) -> bool {
    let az = bitcast<f32>(a.x);
    let bz = bitcast<f32>(b.x);
    return az < bz || (az == bz && a.y < b.y);
}

@compute @workgroup_size(64)
fn cs_sorted(@builtin(local_invocation_index) lane: u32) {
    // Only dispatched when a marked block is present.
    var block = 0u;
    while (block + 1u < arrayLength(&sort_blocks) && sort_blocks[block].draw.z == 0u) { block++; }
    let job = sort_blocks[block];
    let rows = transpose(sort_frame.view_proj);
    for (var j = lane; j < 1024u; j += 64u) {
        var key = vec4<u32>(0x7f7fffffu, 0xffffffffu, 0u, 0u);
        if (j < job.draw.z) {
            let i = job.span.z + j;
            let s = sort_bounds[i];
            if (!(sort_outside(rows[3]+rows[0], s) || sort_outside(rows[3]-rows[0], s) ||
                  sort_outside(rows[3]+rows[1], s) || sort_outside(rows[3]-rows[1], s) ||
                  sort_outside(rows[2], s) || sort_outside(rows[3]-rows[2], s))) {
                let z = (sort_frame.view * vec4<f32>(s.xyz, 1.0)).z;
                key = vec4<u32>(bitcast<u32>(z), sort_source[i*25u+22u], i, 1u);
            }
        }
        sort_keys[j] = key;
    }
    workgroupBarrier();
    // Bitonic compare/exchange. Each lane owns disjoint pairs in a step.
    for (var size = 2u; size <= 1024u; size *= 2u) {
        for (var stride = size/2u; stride > 0u; stride /= 2u) {
            for (var k = lane; k < 512u; k += 64u) {
                let a = (k / stride) * 2u * stride + k % stride;
                let b = a + stride;
                let left = sort_keys[a];
                let right = sort_keys[b];
                if (sort_less(right, left) == ((a & size) == 0u)) {
                    sort_keys[a] = right;
                    sort_keys[b] = left;
                }
            }
            workgroupBarrier();
        }
    }
    for (var j = lane; j < 1024u; j += 64u) {
        let key = sort_keys[j];
        if (key.w != 0u) {
            let dst = job.span.z + j;
            for (var w = 0u; w < 25u; w++) {
                sort_output[dst*25u+w] = sort_source[key.z*25u+w];
            }
            atomicAdd(&sort_args[job.span.w*5u+1u], 1u);
        }
    }
}
