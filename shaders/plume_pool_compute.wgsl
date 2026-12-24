// Bind group 0 of the pass that moves the volumes' pool.
@group(0) @binding(0) var<storage, read> plume_old: array<vec4<u32>>;
@group(0) @binding(1) var<storage, read_write> plume_out: array<vec4<u32>>;
