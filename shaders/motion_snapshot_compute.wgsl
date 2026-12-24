// The fixed-topology stream uses twelve floats per vertex. Only positions
// are needed for historical reprojection.
@group(0) @binding(0) var<storage,read> live_mesh: array<f32>;
@group(0) @binding(1) var<storage,read_write> prior_positions: array<f32>;

@compute @workgroup_size(64)
fn cs_snapshot(@builtin(global_invocation_id) id: vec3<u32>) {
    let dst = id.x * 3u;
    if dst + 2u >= arrayLength(&prior_positions) { return; }
    let src = id.x * 12u;
    prior_positions[dst] = live_mesh[src];
    prior_positions[dst+1u] = live_mesh[src+1u];
    prior_positions[dst+2u] = live_mesh[src+2u];
}
