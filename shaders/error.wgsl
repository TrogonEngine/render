// The error material (god3.error): a magenta and black checker in world
// space, unlit, for draws whose shader never compiled (§3 error policy).
// Keep it trivial: it must always compile.
#include "frame.wgsl"
#include "mesh_input.wgsl"

struct ErrorOut {
    @builtin(position) @invariant clip: vec4<f32>,
    @location(0) world: vec3<f32>,
};

@vertex
fn vs_main(in: VSIn) -> ErrorOut {
    var out: ErrorOut;
    let world = model_of(in)*vec4<f32>(in.pos,1.0);
    out.clip = frame.view_proj*world;
    out.world = world.xyz;
    return out;
}

@fragment
fn fs_main(in: ErrorOut) -> @location(0) vec4<f32> {
    let c = floor(in.world * 2.0);
    let odd = (i32(c.x) + i32(c.y) + i32(c.z)) & 1;
    if (odd == 0) {
        return vec4<f32>(4.0, 0.0, 4.0, 1.0);
    }
    return vec4<f32>(0.02, 0.0, 0.02, 1.0);
}
