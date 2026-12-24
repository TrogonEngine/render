// Traced lighting, last stage (trogon.path_resolve): give the smoothed
// light its surfaces' colours at full resolution and add it to the picture.
// Glass replaces the picture, which only holds what lies behind.
#include "frame.wgsl"
#include "fullscreen.wgsl"
#include "surface_buffer.wgsl"
#include "path_resolve_pass.wgsl"
#include "path_data.wgsl"
#include "path_gloss.wgsl"
#ifdef GLASS
#include "fog.wgsl"
#endif

fn path_word(i: u32) -> u32 { return path_result[i]; }

@vertex
fn vs_main(@builtin(vertex_index) i: u32) -> @builtin(position) vec4<f32> {
    return fullscreen(i, 0.0);
}

@fragment
fn fs_main(@builtin(position) pos: vec4<f32>) -> @location(0) vec4<f32> {
    let px = vec2<i32>(pos.xy);
    if (any(px >= path_size())) { return vec4<f32>(0.0); }
    let s = path_surface(path_at(path_surfaces(false), 3u, px));
    if (s.z <= 0.0) { return vec4<f32>(0.0); }
    let l = path_light(path_at(path_word(13u), 4u, px));
#ifdef GLASS
    if (s.kind != PATH_GLASS) { return vec4<f32>(0.0); }
    var through = max(l.specular, vec3<f32>(0.0));
    if (frame.fog.x > 0.0) {
        let ray = path_ray(vec2<f32>(px), false) * s.z;
        let dir = normalize(ray);
        through = mix(through, fog_light(dir), fog_cover(dir, length(ray)));
    }
    return vec4<f32>(through, 1.0);
#else
    if (s.kind == PATH_GLASS) { return vec4<f32>(0.0); }
    let t = surface_unpack(textureLoad(path_surface_map, px, 0));
    let f0 = mix(vec3<f32>(0.04), t.albedo, t.metal);
    let v = normalize(-path_ray(vec2<f32>(px), false));
    var n = t.normal;
    let facing = dot(n, v);
    if (facing < 0.02) { n = normalize(n + v * (0.02 - facing)); }
    let gloss = path_gloss(f0, max(t.rough, 0.045), max(dot(n, v), 0.0001));
    let c = l.diffuse * t.albedo * (1.0 - t.metal) + l.specular * gloss;
    return vec4<f32>(max(c, vec3<f32>(0.0)), 0.0);
#endif
}
