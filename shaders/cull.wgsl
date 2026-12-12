// Cluster culling (god3.cull, decision 0018): for each instance of a mesh
// with meshlets, every meshlet is tested against the view's frustum and
// its normal cone, and the visible ones copy their indices to the
// instance's range of cull_out, whose DrawIndexedIndirect arguments
// (cull_args, five words a job: index count, instance count, first index,
// base vertex, first instance) count them. cs_reset zeroes the counts
// first, so each view starts afresh.
//
// With occlusion culling, it runs in two phases. cs_cull (before the
// depth prepass) keeps only the meshlets the view drew last frame. The
// prepass draws them, and a depth pyramid is built from its depth. Then
// cs_cull_late tests every meshlet against the pyramid, records which are
// visible for next frame, and appends the visible ones cs_cull left out;
// they are counted again in a second set of arguments, after the first
// (job n + j), which the prepass draws in a second pass. The first set
// then counts both, for the opaque pass.
#include "frame.wgsl"
#include "cull_compute.wgsl"
#include "occlusion_compute.wgsl"

@compute @workgroup_size(64)
fn cs_reset(@builtin(global_invocation_id) id: vec3<u32>) {
    if (id.x < arrayLength(&cull_jobs)) {
        atomicStore(&cull_args[id.x * 5u], 0u);
    }
}

// cs_late_setup starts the late arguments after the meshlets cs_cull kept.
@compute @workgroup_size(64)
fn cs_late_setup(@builtin(global_invocation_id) id: vec3<u32>) {
    let n = arrayLength(&cull_jobs);
    if (id.x < n) {
        let late = (n + id.x) * 5u;
        atomicStore(&cull_args[late], 0u);
        atomicStore(&cull_args[late + 2u], cull_jobs[id.x].meshlets.z + atomicLoad(&cull_args[id.x * 5u]));
    }
}

// The sphere is outside one of the frustum's planes (reverse Z: the near
// plane is z = w, the far one at infinity).
fn outside(c: vec3<f32>, r: f32) -> bool {
    let m = frame.view_proj;
    let row0 = vec4<f32>(m[0].x, m[1].x, m[2].x, m[3].x);
    let row1 = vec4<f32>(m[0].y, m[1].y, m[2].y, m[3].y);
    let row2 = vec4<f32>(m[0].z, m[1].z, m[2].z, m[3].z);
    let row3 = vec4<f32>(m[0].w, m[1].w, m[2].w, m[3].w);
    let planes = array<vec4<f32>, 5>(row3 + row0, row3 - row0, row3 + row1, row3 - row1, row3 - row2);
    for (var i = 0; i < 5; i = i + 1) {
        let p = planes[i];
        if (dot(p.xyz, c) + p.w < -r * length(p.xyz)) {
            return true;
        }
    }
    return false;
}

// occluded is true when the sphere is behind the depth pyramid: the
// nearest corner of its box is farther than the farthest depth in the
// pyramid texels that cover the box on screen.
fn occluded(c: vec3<f32>, r: f32) -> bool {
    var lo = vec2<f32>(3e38);
    var hi = vec2<f32>(-3e38);
    var near = 0.0;
    for (var i = 0u; i < 8u; i = i + 1u) {
        let o = vec3<f32>(f32(i & 1u), f32((i >> 1u) & 1u), f32((i >> 2u) & 1u)) * 2.0 - 1.0;
        let q = frame.view_proj * vec4<f32>(c + o * r, 1.0);
        if (q.w <= 1e-5) {
            return false; // crosses the camera plane
        }
        let ndc = q.xyz / q.w;
        lo = min(lo, ndc.xy);
        hi = max(hi, ndc.xy);
        near = max(near, ndc.z);
    }
    let size = occ_info.size.xy;
    // Pixels: x right, y down.
    let p0 = clamp(vec2<f32>(lo.x * 0.5 + 0.5, 0.5 - hi.y * 0.5) * size, vec2<f32>(0.0), size - 1.0);
    let p1 = clamp(vec2<f32>(hi.x * 0.5 + 0.5, 0.5 - lo.y * 0.5) * size, vec2<f32>(0.0), size - 1.0);
    let a = vec2<u32>(p0);
    let b = vec2<u32>(p1);
    // The finest level where the box spans at most 2x2 texels.
    let last = occ_info.params.x - 1u;
    var l = 0u;
    loop {
        let s = l + 1u;
        if (l >= last || ((b.x >> s) - (a.x >> s) <= 1u && (b.y >> s) - (a.y >> s) <= 1u)) {
            break;
        }
        l = l + 1u;
    }
    let s = l + 1u;
    let lv = occ_info.levels[l];
    let t0 = min(a >> vec2<u32>(s), lv.yz - 1u);
    let t1 = min(b >> vec2<u32>(s), lv.yz - 1u);
    var far = 1.0;
    for (var y = t0.y; y <= t1.y; y = y + 1u) {
        for (var x = t0.x; x <= t1.x; x = x + 1u) {
            far = min(far, occ_hzb[lv.x + y * lv.y + x]);
        }
    }
    return near < far;
}

// The meshlet's sphere in world space, or w < 0 when it is outside the
// frustum or all its triangles face away.
fn test(job: CullJob, m: CullMeshlet) -> vec4<f32> {
    let c = (job.transform * vec4<f32>(m.sphere.xyz, 1.0)).xyz;
    let r = m.sphere.w * job.scale.x;
    if (outside(c, r)) {
        return vec4<f32>(c, -1.0);
    }
    if (m.cone.w < 1.0) {
        let apex = (job.transform * vec4<f32>(m.apex.xyz, 1.0)).xyz;
        let axis = normalize((job.transform * vec4<f32>(m.cone.xyz, 0.0)).xyz);
        if (dot(normalize(apex - frame.camera_pos.xyz), axis) >= m.cone.w) {
            return vec4<f32>(c, -1.0); // every triangle faces away
        }
    }
    return vec4<f32>(c, r);
}

// emit appends the meshlet's indices to job j's output; late also counts
// them in the job's late arguments.
fn emit(j: u32, job: CullJob, m: CullMeshlet, late: bool) {
    let n = m.range.y;
    let at = atomicAdd(&cull_args[j * 5u], n);
    if (late) {
        atomicAdd(&cull_args[(arrayLength(&cull_jobs) + j) * 5u], n);
    }
    let src = job.meshlets.w + m.range.x;
    let dst = job.meshlets.z + at;
    for (var i = 0u; i < n; i = i + 1u) {
        cull_out[dst + i] = cull_indices[src + i];
    }
}

// history is true when occ_visible holds last frame's visibility, which
// the first phase draws.
fn history() -> bool {
    return occ_info.params.z == 1u && occ_info.params.y == 1u;
}

@compute @workgroup_size(64)
fn cs_cull(@builtin(workgroup_id) wg: vec3<u32>, @builtin(local_invocation_index) li: u32) {
    let j = wg.y + wg.z * 65535u;
    if (j >= arrayLength(&cull_jobs)) {
        return;
    }
    let job = cull_jobs[j];
    let k = wg.x * 64u + li;
    if (k >= job.meshlets.y) {
        return;
    }
    let m = cull_meshlets[job.meshlets.x + k];
    if (test(job, m).w < 0.0) {
        return;
    }
    if (history() && occ_visible[job.visible.x + k] == 0u) {
        return; // hidden last frame: left for cs_cull_late
    }
    emit(j, job, m, false);
}

@compute @workgroup_size(64)
fn cs_cull_late(@builtin(workgroup_id) wg: vec3<u32>, @builtin(local_invocation_index) li: u32) {
    let j = wg.y + wg.z * 65535u;
    if (j >= arrayLength(&cull_jobs)) {
        return;
    }
    let job = cull_jobs[j];
    let k = wg.x * 64u + li;
    if (k >= job.meshlets.y) {
        return;
    }
    let m = cull_meshlets[job.meshlets.x + k];
    let v = job.visible.x + k;
    let drawn = !history() || occ_visible[v] != 0u;
    let s = test(job, m);
    if (s.w < 0.0) {
        occ_visible[v] = 0u;
        return;
    }
    if (occluded(s.xyz, s.w)) {
        occ_visible[v] = 0u;
        return;
    }
    occ_visible[v] = 1u;
    if (!drawn) {
        emit(j, job, m, true);
    }
}
