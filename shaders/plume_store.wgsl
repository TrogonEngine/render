// Copies the volumes' pool into a larger one.
#include "plume_pool_compute.wgsl"

@compute @workgroup_size(64)
fn cs_plume_grow(@builtin(global_invocation_id) id: vec3<u32>) {
    let k = id.x + id.y * 4194240u;
    if (k < arrayLength(&plume_old)) { plume_out[k] = plume_old[k]; }
}
