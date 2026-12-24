#include "types.wgsl"

// The same buffers as the opaque camera pass. An ordered batch needs
// the full view matrix to match transparent depth, even for orthographic
// projection. Binding zero therefore covers the entire Frame.
@group(0) @binding(0) var<uniform> sort_frame: Frame;
@group(0) @binding(1) var<storage, read> sort_blocks: array<CasterBlock>;
// Mixed records pack signed layers, packet IDs and slots alongside depth.
// Load raw words so floating-point denormal handling cannot erase a layer.
@group(0) @binding(2) var<storage, read> sort_bounds: array<vec4<u32>>;
@group(0) @binding(3) var<storage, read> sort_source: array<u32>;
@group(0) @binding(4) var<storage, read_write> sort_output: array<u32>;
@group(0) @binding(5) var<storage, read_write> sort_args: array<atomic<u32>>;

// One workgroup sorts one tile of a translucent batch. Keys contain
// ascending view Z (back to front), packet index for ties and source slot.
// Rejected instances and padding share a sentinel that sorts last.
var<workgroup> sort_keys: array<vec4<u32>, 1024>;

fn sort_outside(p: vec4<f32>, s: vec4<f32>) -> bool {
    return dot(p.xyz, s.xyz) + p.w < -s.w * length(p.xyz);
}

// Match Go's cmp.Compare on depth. Fold the signed zeros together and
// place NaNs before numeric values, preserving a total order even if
// an extreme transform overflows. Rejected entries sort after +Inf.
fn sort_depth(z: f32) -> u32 {
    let bits = bitcast<u32>(z);
    let magnitude = bits & 0x7fffffffu;
    if (magnitude == 0u) { return 0x80000000u; }
    if (magnitude > 0x7f800000u) { return 0u; }
    return select(bits ^ 0x80000000u, ~bits, bits >= 0x80000000u);
}

fn sort_less(a: vec4<u32>, b: vec4<u32>) -> bool {
    // Slot breaks ties between rejected entries, so every merged
    // record gets a unique destination even in a fully culled tile.
    if (a.x != b.x) { return a.x < b.x; }
    if (a.y != b.y) { return a.y < b.y; }
    return a.z < b.z;
}

fn sort_expand(job: CasterBlock, j: u32, key: vec4<u32>) {
    if (key.y == 0xffffffffu) { return; }
    let dst = job.span.z + j;
    for (var w = 0u; w < 25u; w++) {
        sort_output[dst*25u+w] = sort_source[key.z*25u+w];
    }
    atomicAdd(&sort_args[job.span.w*5u+1u], 1u);
}

// Scratch keys alternate between two disjoint sets of four of words in
// each 25-word output record. No auxiliary buffers or readback.
fn sort_store(i: u32, offset: u32, key: vec4<u32>) {
    let dst = i*25u + offset;
    sort_output[dst] = key.x;
    sort_output[dst+1u] = key.y;
    sort_output[dst+2u] = key.z;
    sort_output[dst+3u] = key.w;
}

fn sort_load(i: u32, offset: u32) -> vec4<u32> {
    let src = i*25u + offset;
    return vec4<u32>(sort_output[src], sort_output[src+1u], sort_output[src+2u], sort_output[src+3u]);
}

fn sort_tile(lane: u32) {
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
}

@compute @workgroup_size(64)
fn cs_sorted(@builtin(local_invocation_index) lane: u32, @builtin(workgroup_id) tile: vec3<u32>) {
    let job = sort_blocks[sort_blocks[0].draw.w];
    let start = tile.x * 1024u;
    let rows = transpose(sort_frame.view_proj);
    for (var j = lane; j < 1024u; j += 64u) {
        var key = vec4<u32>(0xffffffffu, 0xffffffffu, start + j, 0u);
        if (start + j < job.draw.z) {
            let i = job.span.z + start + j;
            let s = bitcast<vec4<f32>>(sort_bounds[i]);
            if (!(sort_outside(rows[3]+rows[0], s) || sort_outside(rows[3]-rows[0], s) ||
                  sort_outside(rows[3]+rows[1], s) || sort_outside(rows[3]-rows[1], s) ||
                  sort_outside(rows[2], s) || sort_outside(rows[3]-rows[2], s))) {
                let z = (sort_frame.view * vec4<f32>(s.xyz, 1.0)).z;
                key = vec4<u32>(sort_depth(z), sort_source[i*25u+22u], i, 1u);
            }
        }
        sort_keys[j] = key;
    }
    sort_tile(lane);
    for (var j = lane; j < 1024u; j += 64u) {
        let key = sort_keys[j];
        if (job.draw.z <= 1024u) {
            sort_expand(job, j, key);
        } else if (start + j < job.draw.z) {
            sort_store(job.span.z + start + j, 0u, key);
        }
    }
}

// Each invocation binary searches the sibling run for the number of
// keys that precede its own. This rank plus its position within the
// original run gives the merged position, including a short last tile.
@compute @workgroup_size(64)
fn cs_merge(@builtin(global_invocation_id) id: vec3<u32>, @builtin(num_workgroups) grid: vec3<u32>) {
    let job = sort_blocks[sort_blocks[0].draw.w];
    let j = id.x + (id.y + id.z * grid.y) * grid.x * 64u;
    if (j >= job.draw.z) { return; }
    let width = grid.y * 1024u;
    // The height is a power of two. Odd exponents read the second set.
    let src = select(0u, 4u, (grid.y & 0xaaaaaaaau) != 0u);
    let key = sort_load(job.span.z + j, src);
    if (width >= job.draw.z) {
        sort_expand(job, j, key);
        return;
    }
    let run = j / width;
    let sibling = (run ^ 1u) * width;
    var low = 0u;
    var high = min(sibling + width, job.draw.z) - min(sibling, job.draw.z);
    while (low < high) {
        let mid = (low + high) / 2u;
        if (sort_less(sort_load(job.span.z + sibling + mid, src), key)) {
            low = mid + 1u;
        } else {
            high = mid;
        }
    }
    let dst = (run & 0xfffffffeu) * width + j % width + low;
    sort_store(job.span.z + dst, 4u - src, key);
}


// Two material records per vector after the depth keys. Material selects
// the draw descriptor and the second word is either a local rank
// for depth-partitioned streams or the source slot for world streams.
fn mixed_material(i: u32, count: u32) -> vec2<u32> {
    let groups = sort_bounds[count + i/2u];
    return select(groups.xy, groups.zw, (i & 1u) != 0u);
}

fn mixed_rank(i: u32, job: CasterBlock) -> u32 {
    let info = mixed_material(i, job.draw.z);
    return select(info.y, info.x, (job.draw.x & 1u) != 0u);
}

// A fixed material schedule accepts world-space spheres directly.
// Billboards and depth-partitioned streams arrive with layer, depth
// and packet tie-breaker. Both share the same total order.
fn mixed_key(i: u32, job: CasterBlock) -> vec4<u32> {
    let raw = sort_bounds[i];
    if ((job.draw.x & 1u) != 0u) {
        let info = mixed_material(i, job.draw.z);
        if (sort_blocks[1u + info.x].draw.z == 4u) {
            let item = bitcast<vec4<f32>>(raw);
            let rows = transpose(sort_frame.view_proj);
            // Match the stable camera used for CPU rejection, even with TAA.
            let x = rows[0] - sort_frame.temporal_jitter.x * rows[3];
            let y = rows[1] - sort_frame.temporal_jitter.y * rows[3];
            if (sort_outside(rows[3]+x, item) || sort_outside(rows[3]-x, item) ||
                sort_outside(rows[3]+y, item) || sort_outside(rows[3]-y, item) ||
                sort_outside(rows[2], item) || sort_outside(rows[3]-rows[2], item)) {
                // Keep rejected inputs unique and ahead of tile padding.
                return vec4<u32>(0xffffffffu, 0xffffffffu, i, i);
            }
            let z = (sort_frame.view * vec4<f32>(item.xyz, 1.0)).z;
            let packet = sort_source[info.y*25u+22u] - 1u;
            return vec4<u32>(0x80000000u, sort_depth(z), packet, i);
        }
    }
    return vec4<u32>(raw.x ^ 0x80000000u, sort_depth(bitcast<f32>(raw.y)), raw.z, i);
}

@compute @workgroup_size(64)
fn cs_mixed(@builtin(local_invocation_index) lane: u32, @builtin(workgroup_id) tile: vec3<u32>) {
    let job = sort_blocks[0];
    let count = job.draw.z;
    let start = tile.x * 1024u;
    for (var j = lane; j < 1024u; j += 64u) {
        let i = start + j;
        var key = vec4<u32>(0xffffffffu);
        if (i < count) {
            key = mixed_key(i, job);
        }
        sort_keys[j] = key;
    }
    sort_tile(lane);
    for (var j = lane; j < 1024u; j += 64u) {
        if (start + j < count) {
            sort_store(start + j, 0u, sort_keys[j]);
        }
    }
}

// Each group emits one disjoint interval of the globally sorted key
// stream. The first command of an interval always starts its own run,
// so no lane reads a neighboring workgroup's instance data.
@compute @workgroup_size(64)
fn cs_mixed_draw(@builtin(local_invocation_index) lane: u32,
                 @builtin(workgroup_id) id: vec3<u32>, @builtin(num_workgroups) grid: vec3<u32>) {
    let job = sort_blocks[0];
    let part = id.x + id.y*grid.x;
    if (part >= job.span.w) { return; }
    let segment = sort_blocks[1u + job.span.y + part];
    let world = (job.draw.x & 1u) != 0u;
    let zero_base = (job.draw.x & 2u) != 0u;
    let count = job.draw.z;
    let offset = job.draw.y;
    let width = (segment.span.y + 63u) / 64u;
    let start = segment.span.x + lane * width;
    let stop = segment.span.x + segment.span.y;
    let end = min(start + width, stop);
    for (var i = lane; i < segment.span.w * 5u; i += 64u) {
        atomicStore(&sort_args[segment.span.z * 5u + i], 0u);
    }
    var prior = 0u;
    if (!zero_base && lane > 0u && start < stop) {
        prior = mixed_rank(sort_load(start - 1u, offset).w, job);
    }
    var last = prior;
    var descents = 0u;
    for (var i = start; !zero_base && i < end; i++) {
        let record = sort_load(i, offset);
        if (record.y == 0xffffffffu) { break; }
        let rank = mixed_rank(record.w, job);
        descents += select(0u, 1u, rank < last);
        last = rank;
    }
    sort_keys[lane] = vec4<u32>(descents);
    // Finish reading neighboring keys before overwriting them with
    // instance data, and finish clearing the argument buffer.
    storageBarrier();
    workgroupBarrier();
    if (start >= stop) { return; }
    var cycle = 0u;
    for (var j = 0u; j < lane; j++) {
        cycle += sort_keys[j].x;
    }
    last = prior;
    for (var i = start; i < end; i++) {
        let record = sort_load(i, offset);
        if (record.y == 0xffffffffu) { break; }
        let key = record.w;
        let material = mixed_material(key, count);
        let rank = select(material.y, material.x, world);
        // Without indirect firstInstance the host binds the slot's byte
        // offset. Each visible instance activates a single, distinct draw.
        cycle = select(cycle + select(0u, 1u, rank < last), i - segment.span.x, zero_base);
        let dst = (segment.span.z + cycle * segment.draw.x + rank) * 5u;
        if (zero_base || i == segment.span.x || last != rank) {
            let draw = sort_blocks[1u + material.x].draw;
            atomicStore(&sort_args[dst], draw.x);
            atomicStore(&sort_args[dst + 2u], draw.y);
            // Indexed mesh commands use field 4 for firstInstance.
            // Billboard commands are non-indexed and use field 3.
            atomicStore(&sort_args[dst + draw.z], select(i, 0u, zero_base));
        }
        atomicAdd(&sort_args[dst + 1u], 1u);
        let src = select(sort_bounds[key].w, material.y, world) * 25u;
        for (var w = 0u; w < 25u; w++) {
            sort_output[i*25u+w] = sort_source[src+w];
        }
        last = rank;
    }
}
