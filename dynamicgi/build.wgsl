// Sort triangle indices, keeping the triangles in packet order for sparse
// uploads. Each pass reads completed work from the preceding compute pass.
struct Step {
    count: u32, leaves: u32, width: u32, source: u32,
};
@group(0) @binding(0) var<uniform> step: Step;
@group(0) @binding(1) var<storage,read_write> nodes: array<Node>;
@group(0) @binding(2) var<storage,read> triangles: array<Triangle>;
@group(0) @binding(3) var<storage,read_write> keys: array<vec2<u32>>;

var<workgroup> low: array<vec3<f32>,128>;
var<workgroup> high: array<vec3<f32>,128>;
var<workgroup> tile: array<vec2<u32>,128>;

fn center(t: Triangle) -> vec3<f32> {
    return t.a + t.e1/3.0 + t.e2/3.0;
}

fn reduceBounds(lane: u32, lo: vec3<f32>, hi: vec3<f32>) {
    low[lane] = lo;
    high[lane] = hi;
    for (var gap = 64u; gap > 0u; gap >>= 1u) {
        workgroupBarrier();
        if (lane < gap) {
            low[lane] = min(low[lane],low[lane+gap]);
            high[lane] = max(high[lane],high[lane+gap]);
        }
    }
}

// The node buffer is free until construction starts. Use its first records
// for a parallel reduction over tiles, then store the range after both runs.
@compute @workgroup_size(128)
fn tileBounds(@builtin(local_invocation_index) lane: u32,
              @builtin(workgroup_id) group: vec3<u32>, @builtin(num_workgroups) dims: vec3<u32>) {
    let block = group.y*dims.x + group.x;
    let i = min(block*128u+lane,step.count-1u);
    let p = center(triangles[i]);
    reduceBounds(lane,p,p);
    if (lane == 0u && block*128u < step.count) {
        nodes[block].lo = low[0];
        nodes[block].hi = high[0];
    }
}

@compute @workgroup_size(128)
fn sceneBounds(@builtin(local_invocation_index) lane: u32) {
    let blocks = (step.count+127u)/128u;
    var lo = nodes[min(lane,blocks-1u)].lo;
    var hi = nodes[min(lane,blocks-1u)].hi;
    for (var i = lane+128u; i < blocks; i += 128u) {
        lo = min(lo,nodes[i].lo);
        hi = max(hi,nodes[i].hi);
    }
    reduceBounds(lane,lo,hi);
    if (lane == 0u) {
        let end = 2u*step.count;
        keys[end] = bitcast<vec2<u32>>(low[0].xy);
        keys[end+1u] = bitcast<vec2<u32>>(high[0].xy);
        keys[end+2u] = bitcast<vec2<u32>>(vec2<f32>(low[0].z,high[0].z));
    }
}

// Spread 10 bits per axis into a 30-bit Morton code.
fn spread(v: u32) -> u32 {
    var x = (v | (v<<16u)) & 0x030000ffu;
    x = (x | (x<<8u)) & 0x0300f00fu;
    x = (x | (x<<4u)) & 0x030c30c3u;
    return (x | (x<<2u)) & 0x09249249u;
}
fn before(a: vec2<u32>, b: vec2<u32>) -> bool {
    return a.x < b.x || (a.x == b.x && a.y < b.y);
}

fn bitonicSort(lane: u32, width: u32) {
    for (var size = 2u; size <= width; size <<= 1u) {
        for (var gap = size>>1u; gap > 0u; gap >>= 1u) {
            workgroupBarrier();
            let peer = lane ^ gap;
            if (lane < peer) {
                let a = tile[lane];
                let b = tile[peer];
                if (before(b,a) == ((lane & size)==0u)) {
                    tile[lane] = b;
                    tile[peer] = a;
                }
            }
        }
    }
    workgroupBarrier();
}

@compute @workgroup_size(128)
fn sortTiles(@builtin(local_invocation_index) lane: u32,
             @builtin(workgroup_id) group: vec3<u32>, @builtin(num_workgroups) dims: vec3<u32>) {
    let i = (group.y*dims.x + group.x)*128u+lane;
    let end = 2u*step.count;
    let z = bitcast<vec2<f32>>(keys[end+2u]);
    let lo = vec3<f32>(bitcast<vec2<f32>>(keys[end]),z.x);
    let hi = vec3<f32>(bitcast<vec2<f32>>(keys[end+1u]),z.y);
    var key = vec2<u32>(0xffffffffu);
    if (i < step.count) {
        let unit = (center(triangles[i])-lo)/max(hi-lo,vec3<f32>(1e-20));
        let p = vec3<u32>(clamp(unit*1024.0,vec3<f32>(0.0),vec3<f32>(1023.0)));
        key = vec2<u32>(spread(p.x) | (spread(p.y)<<1u) | (spread(p.z)<<2u),i);
    }
    tile[lane] = key;
    bitonicSort(lane,128u);
    if (i < step.count) { keys[i] = tile[lane]; }
}

// Each key's destination is its rank in its own run plus the number of
// smaller keys in the other run. Source ID breaks ties, so ranks are unique.
@compute @workgroup_size(128)
fn mergeRuns(@builtin(global_invocation_id) id: vec3<u32>, @builtin(num_workgroups) dims: vec3<u32>) {
    let i = id.y*dims.x*128u+id.x;
    if (i >= step.count) { return; }
    let key = keys[step.source+i];
    let start = i & ~(step.width-1u);
    let other = start ^ step.width;
    var left = other;
    var right = min(other+step.width,step.count);
    while (left < right) {
        let mid = (left+right)>>1u;
        if (before(keys[step.source+mid],key)) {
            left = mid+1u;
        } else {
            right = mid;
        }
    }
    let rank = min(start,other) + (i-start) + (left-other);
    keys[step.count-step.source+rank] = key;
}

// Balanced leaf ranges hold up to four references. In preorder a left turn
// advances by one node and a right turn skips a whole left subtree as well.
fn writeNode(i: u32, span: u32, mapLeaves: bool) {
    let first = i*span;
    let index = 2u*first + firstTrailingBit(step.leaves/span) - countOneBits(first);
    var node: Node;
    node.escape = index+2u*span-1u;
    if (span == 1u) {
        let base = step.count/step.leaves;
        let extra = step.count%step.leaves;
        let start = i*base + min(i,extra);
        node.count = base + select(0u,1u,i<extra);
        for (var j=0u; j<node.count; j++) {
            let tri = keys[step.source+start+j].y;
            node.ids[j] = tri;
            // Reuse the idle merge run as a reverse lookup for sparse refits.
            if (mapLeaves) { keys[step.count-step.source+tri] = vec2<u32>(i,0u); }
            let t = triangles[tri];
            let b = t.a+t.e1;
            let c = t.a+t.e2;
            if (j==0u) { node.lo = t.a; node.hi = t.a; }
            node.lo = min(node.lo,min(t.a,min(b,c)));
            node.hi = max(node.hi,max(t.a,max(b,c)));
        }
    } else {
        let a = nodes[index+1u];
        let b = nodes[index+span];
        node.lo = min(a.lo,b.lo);
        node.hi = max(a.hi,b.hi);
    }
    nodes[index] = node;
}

@compute @workgroup_size(128)
fn buildLevel(@builtin(global_invocation_id) id: vec3<u32>, @builtin(num_workgroups) dims: vec3<u32>) {
    let i = id.y*dims.x*128u+id.x;
    if (i < step.width) { writeNode(i,step.leaves/step.width,true); }
}

// Sort the affected leaves once. At every level the first lane in a
// subtree owns its bounds. This changes exactly when a span exceeds the
// XOR with the preceding leaf (the high differing bit is their split).
var<workgroup> changes: vec2<u32>;
@compute @workgroup_size(64)
fn refitBranches(@builtin(local_invocation_index) lane: u32) {
    let end = step.count*2u;
    if (lane == 0u) { changes = keys[end]; }
    let run = workgroupUniformLoad(&changes);
    var leaf = 0xffffffffu;
    if (lane < run.x) {
        var tri = run.y + lane;
        if (run.y == step.count) { tri = keys[end+1u+lane].x; }
        leaf = keys[step.count-step.source+tri].x;
    }
    tile[lane] = vec2<u32>(leaf,0u);
    // Pad only to the next power of two, skipping all swaps for one edit.
    let width = 1u << (32u - countLeadingZeros(max(1u,run.x)-1u));
    bitonicSort(lane,width);
    leaf = tile[lane].x;
    var last = step.leaves;
    if (lane > 0u) { last = leaf ^ tile[lane-1u].x; }
    for (var span=1u; span<=step.leaves; span*=2u) {
        if (lane < run.x && span <= last) { writeNode(leaf/span,span,false); }
        storageBarrier();
    }
}
