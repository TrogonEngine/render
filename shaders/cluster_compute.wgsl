// Eight lanes per cell, in brightest-first order. Each lane handles a
// contiguous group of 32 lights. Fixed capacity keeps all selected lights
// even if every cell is lit, without a global allocator or CPU readback.
struct ClusterBox {
    low: vec4<f32>,
    high: vec4<f32>,
    sphere: vec4<f32>,
};
struct ClusterLight {
    position_range: vec4<f32>,
    direction_sin: vec4<f32>,
    cone: vec4<f32>,
    span_min: vec4<u32>,
    span_max: vec4<u32>,
};
@group(0) @binding(0) var<storage,read> cell_boxes: array<ClusterBox>;
@group(0) @binding(1) var<storage,read> cell_lights: array<ClusterLight>;
@group(0) @binding(2) var<storage,read_write> cell_ranges: array<vec2<u32>>;
@group(0) @binding(3) var<storage,read_write> cell_indices: array<u32>;

fn cell_hit(l: ClusterLight, b: ClusterBox, tile: vec3<u32>) -> bool {
    if (any(tile < l.span_min.xyz) || any(tile > l.span_max.xyz)) { return false; }
    let p = l.position_range.xyz;
    let r = l.position_range.w;
    let d = max(max(b.low.xyz-p,p-b.high.xyz),vec3<f32>(0.0));
    if (d.x*d.x+d.y*d.y+d.z*d.z > r*r) { return false; }
    // The last depth slice is open ended.
    if (l.cone.y==0.0 || b.sphere.w<0.0) { return true; }
    let to = b.sphere.xyz-p;
    let along = dot(to,l.direction_sin.xyz);
    let side = sqrt(max(dot(to,to)-along*along,0.0));
    return l.cone.x*side-l.direction_sin.w*along <= b.sphere.w &&
           along >= -b.sphere.w && along <= r+b.sphere.w;
}

var<workgroup> hits_per_lane: array<u32,64>;
@compute @workgroup_size(64)
fn cs_clusters(@builtin(global_invocation_id) id: vec3<u32>,
               @builtin(local_invocation_index) lane: u32) {
    let cell = id.x/8u;
    let chunk = lane%8u;

    let width = cell_lights[0].span_min.w;
    let height = cell_lights[0].span_max.w;
    let tile = vec3<u32>(cell%width,(cell/width)%height,cell/(width*height));
    let b = cell_boxes[cell];
    let start = chunk*32u;
    let end = min(start+32u,u32(cell_lights[0].cone.z));
    var mask = 0u;
    for (var i=start; i<end; i++) {
        if (cell_hit(cell_lights[i],b,tile)) { mask |= 1u<<(i-start); }
    }
    hits_per_lane[lane] = countOneBits(mask);
    workgroupBarrier();
    var offset = cell*256u;
    for (var i=lane-chunk; i<lane; i++) { offset+=hits_per_lane[i]; }
    if (chunk==7u) {
        cell_ranges[cell] = vec2<u32>(cell*256u,offset-cell*256u+hits_per_lane[lane]);
    }
    while (mask!=0u) {
        cell_indices[offset]=start+firstTrailingBit(mask);
        mask &= mask-1u;
        offset++;
    }
}
