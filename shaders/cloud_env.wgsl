// Painted clouds into the capture of the sky, which lights the scene and
// which rays see that miss it (god3.cloud_env).
#include "env.wgsl"
#include "cloud_cover.wgsl"

@fragment
fn fs_clouds(in: FaceOut) -> @location(0) vec4<f32> {
    let ray = cloud_march(face_dir(in.face_mip % 6u, in.uv), 1e9, 0.5);
    return vec4<f32>(ray.light, 1.0 - ray.through);
}
