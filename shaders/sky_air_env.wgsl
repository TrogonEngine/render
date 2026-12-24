// The physically based sky into the capture cube (god3.sky_air_env), which
// lights the scene and which rays see that miss it.
#include "env.wgsl"
#include "sky_air.wgsl"

@fragment
fn fs_air(in: FaceOut) -> @location(0) vec4<f32> {
    return vec4<f32>(air_march(face_dir(in.face_mip % 6u, in.uv), 1e9, 24u, true).light, 1.0);
}
