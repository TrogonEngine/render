// Copies the particles for the frame to draw, while the simulation goes on
// with its own on another queue. See liquid_async.go.
@group(0) @binding(0) var<storage, read> shown_from: array<vec4<f32>>;
@group(0) @binding(1) var<storage, read_write> shown: array<vec4<f32>>;

@compute @workgroup_size(64)
fn cs_liquid_show(@builtin(global_invocation_id) id: vec3<u32>) {
    if (id.x < arrayLength(&shown)) {
        shown[id.x] = shown_from[id.x];
    }
}
