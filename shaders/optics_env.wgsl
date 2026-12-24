// Rainbows and halos into the capture of the sky (god3.rainbow_env,
// god3.halo_env), for reflections and for rays that miss the scene.
#include "env.wgsl"
#include "optics.wgsl"

@fragment
fn fs_rainbow(in: FaceOut) -> @location(0) vec4<f32> {
    return vec4<f32>(rainbow(face_dir(in.face_mip % 6u, in.uv), 1e9), 0.0);
}

@fragment
fn fs_halo(in: FaceOut) -> @location(0) vec4<f32> {
    return vec4<f32>(halo(face_dir(in.face_mip % 6u, in.uv)), 0.0);
}
