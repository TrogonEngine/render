// The two tables of a view (god3.sky_air_view and god3.sky_air_far): the sky
// around the camera, and the air at 32 distances in front of it.
#include "frame.wgsl"
#include "sky_air.wgsl"
#include "fullscreen.wgsl"

@vertex
fn vs_main(@builtin(vertex_index) i: u32) -> @builtin(position) vec4<f32> {
    return fullscreen(i, 0.0);
}

@fragment
fn fs_view(@builtin(position) pos: vec4<f32>) -> @location(0) vec4<f32> {
    let dir = air_view_dir((pos.xy - 0.5) / vec2<f32>(255.0, 127.0));
    return vec4<f32>(air_march(dir, 1e9, 30u, true).light, 1.0);
}

@fragment
fn fs_far(@builtin(position) pos: vec4<f32>) -> @location(0) vec4<f32> {
    let tile = floor(pos.xy / AIR_TILE);
    let uv = (pos.xy - tile * AIR_TILE) / AIR_TILE;
    let near = frame.inv_view_proj * vec4<f32>(uv.x * 2.0 - 1.0, 1.0 - uv.y * 2.0, 1.0, 1.0);
    let dir = normalize(near.xyz / near.w - frame.camera_pos.xyz);
    let slice = (tile.y * 8.0 + tile.x + 1.0) / AIR_SLICES;
    let a = air_march(dir, slice * slice * air.haze_loss.w, 4u + u32(slice * 14.0), false);
    return vec4<f32>(a.light, 1.0 - dot(a.through, vec3<f32>(1.0 / 3.0)));
}
