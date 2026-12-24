// An aurora into the capture of the sky (god3.aurora_env), which lights the
// scene and which rays see that miss it.
#include "env.wgsl"
#include "aurora.wgsl"

@fragment
fn fs_aurora(in: FaceOut) -> @location(0) vec4<f32> {
    return vec4<f32>(aurora_light(face_dir(in.face_mip % 6u, in.uv)), 0.0);
}
