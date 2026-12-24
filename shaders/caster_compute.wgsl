#include "types.wgsl"

// One shadow layer at a time. The next layer reuses both output buffers
// after the previous layer's render pass has consumed them.
@group(0) @binding(0) var<uniform> caster_view: ShadowPass;
@group(0) @binding(1) var<storage, read> caster_blocks: array<CasterBlock>;
@group(0) @binding(2) var<storage, read> caster_bounds: array<vec4<f32>>;
@group(0) @binding(3) var<storage, read> caster_source: array<u32>;
@group(0) @binding(4) var<storage, read_write> caster_output: array<u32>;
@group(0) @binding(5) var<storage, read_write> caster_args: array<atomic<u32>>;

// Only the first block of each batch owns the reset. Bind the vertex
// buffer at the batch base so firstInstance is zero on every backend.
@compute @workgroup_size(1)
fn cs_reset(@builtin(global_invocation_id) id: vec3<u32>) {
    let job = caster_blocks[id.x];
    if (job.span.x != job.span.z) { return; }
    let a = job.span.w * 5u;
    atomicStore(&caster_args[a], job.draw.x);
    atomicStore(&caster_args[a+1u], 0u);
    atomicStore(&caster_args[a+2u], job.draw.y);
    atomicStore(&caster_args[a+3u], 0u);
    atomicStore(&caster_args[a+4u], 0u);
}

// Match casterPlanes and reaches. Never reject at the near plane:
// shadow depth clamping may still project such objects onto the map.
fn caster_outside(p: vec4<f32>, s: vec4<f32>) -> bool {
    return dot(p.xyz, s.xyz) + p.w < -s.w * length(p.xyz);
}

@compute @workgroup_size(64)
fn cs_compact(@builtin(workgroup_id) group_id: vec3<u32>,
              @builtin(local_invocation_index) lane: u32) {
    let span = caster_blocks[group_id.x].span;
    if (lane >= span.y) { return; }
    let i = span.x + lane;
    let s = caster_bounds[i];
    let light = caster_view.reach;
    let d = s.xyz - light.xyz;
    let radius = s.w + light.w;
    if (light.w > 0.0 && dot(d, d) > radius * radius) { return; }
    compact_visible(span, i, s, false);
}

// Frame and ShadowPass start with the same view-projection matrix.
// No other fields in the camera uniform are accessed by this entry.
@compute @workgroup_size(64)
fn cs_visible(@builtin(workgroup_id) group_id: vec3<u32>,
              @builtin(local_invocation_index) lane: u32) {
    if (caster_blocks[group_id.x].draw.z != 0u) { return; }
    let span = caster_blocks[group_id.x].span;
    if (lane >= span.y) { return; }
    let i = span.x + lane;
    compact_visible(span, i, caster_bounds[i], true);
}

fn compact_visible(span: vec4<u32>, i: u32, s: vec4<f32>, camera: bool) {
    let rows = transpose(caster_view.view_proj);
    if (camera && caster_outside(rows[3] - rows[2], s)) { return; }
    if (caster_outside(rows[3] + rows[0], s) || caster_outside(rows[3] - rows[0], s) ||
        caster_outside(rows[3] + rows[1], s) || caster_outside(rows[3] - rows[1], s) ||
        caster_outside(rows[2], s)) { return; }

    // Only opaque or depth draws are eligible. Copy the complete
    // packed instance (including palette, morph, fade and probe fields).
    let dst = span.z + atomicAdd(&caster_args[span.w * 5u + 1u], 1u);
    for (var w = 0u; w < 25u; w++) {
        caster_output[dst * 25u + w] = caster_source[i * 25u + w];
    }
}
