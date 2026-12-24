// Rainbows and halos in the view, added to what is there (god3.rainbow,
// god3.halo).
#include "frame.wgsl"
#include "optics.wgsl"
#include "cloud_depth.wgsl"
#include "fullscreen.wgsl"

@vertex
fn vs_main(@builtin(vertex_index) i: u32) -> @builtin(position) vec4<f32> {
    return fullscreen(i, 0.0);
}

struct OpticsRay {
    dir: vec3<f32>,
    limit: f32,
};

fn optics_ray(pos: vec2<f32>) -> OpticsRay {
    let depth = textureLoad(cloud_depth, vec2<i32>(pos), 0);
    let uv = pos * frame.viewport.zw;
    let at = frame.inv_proj * vec4<f32>(uv.x * 2.0 - 1.0, 1.0 - uv.y * 2.0, select(1.0, depth, depth > 0.0), 1.0);
    let v = at.xyz / at.w;
    var out: OpticsRay;
    out.dir = normalize((vec4<f32>(v, 0.0) * frame.view).xyz);
    out.limit = select(1e9, length(v), depth > 0.0);
    return out;
}

@fragment
fn fs_rainbow(@builtin(position) pos: vec4<f32>) -> @location(0) vec4<f32> {
    let ray = optics_ray(pos.xy);
    return vec4<f32>(rainbow(ray.dir, ray.limit), 0.0);
}

@fragment
fn fs_halo(@builtin(position) pos: vec4<f32>) -> @location(0) vec4<f32> {
    let ray = optics_ray(pos.xy);
    if (ray.limit < 1e8) { return vec4<f32>(0.0); }
    return vec4<f32>(halo(ray.dir), 0.0);
}
