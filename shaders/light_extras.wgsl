// The lighting few scenes need, compiled only into the variant that
// light_extras.go picks.

// The light channels the surface is not in. The fragment shader sets it;
// what has no channels of its own (particles, decals, water) is in all.
var<private> surface_unshared: u32 = 0u;

// Two channel masks, given as the channels each leaves out, meet unless
// together they leave out all eight.
fn shares_channel(unshared: u32) -> bool {
    return ((unshared | surface_unshared) & 255u) != 255u;
}

// encodeLight adds the channels a light leaves out to its type as a
// fraction in 1/1024ths, too small to change the type other shaders read.
fn light_unshared(k: u32) -> u32 {
    return u32(fract(lights[k].direction_type.w * 4.0) * 256.0);
}

fn sun_channel() -> f32 {
    return select(0.0, 1.0, shares_channel(frame.light_extra.y));
}

#include "tube_geometry.wgsl"
#include "light_image.wgsl"
#include "light_image_area.wgsl"
#include "moon.wgsl"

// The picture of the light at index k, from one, or 0: encodeLight adds it
// to the shadow slot in 1/128ths.
fn light_picture(k: u32) -> u32 {
    return u32(fract(lights[k].color_shadow.w) * 128.0 + 0.5);
}

// How wide a pixel is at world, over its distance from the light.
fn picture_pixel(world: vec3<f32>, to_light: f32) -> f32 {
    return 2.0 * length(world - frame.camera_pos.xyz) / (frame.proj[1][1] * frame.viewport.y * max(to_light, 1e-3));
}

// tube_light adds the tube light at index k: area_light for a capsule,
// shadowed from its centre by a cube of maps like a point light.
fn tube_light(k: u32, world: vec3<f32>, n: vec3<f32>, v: vec3<f32>, diffuse: vec3<f32>, f0: vec3<f32>, rough: f32, spin: vec2<f32>, recovered: vec3<f32>) -> vec4<f32> {
    let at = lights[k].position_range;
    let to = world - at.xyz;
    let cone = lights[k].cone;
    if (dot(n, to) >= abs(dot(n, cone.xyz)) + cone.w) {
        return vec4<f32>(0.0);
    }
    let t = tube_facing(to, cone.xyz, cone.w);
    let f = t.past / (at.w * at.w);
    if (f >= 1.0) {
        return vec4<f32>(0.0);
    }
    var window = (1.0 - f * f) * (1.0 - f * f);
    let slot = lights[k].color_shadow.w;
    if (slot >= 0.0) {
        window = window * slot_shadow(u32(slot) + local_shadow_face(to, vec4<f32>(0.0), 0.0), world, n, length(to), spin);
        if (window <= 0.0) {
            return vec4<f32>(0.0);
        }
    }
    let strip = area_shape(to, t.right, t.up, 2u, n, v);
    let fit = ltc_fit(rough, dot(n, v));
    let flat = mat3x3<f32>(vec3<f32>(1.0, 0.0, 0.0), vec3<f32>(0.0, 1.0, 0.0), vec3<f32>(0.0, 0.0, 1.0));
    var spec = area_form_factor(fit.minv, strip, true);
    var diff = area_form_factor(flat, strip, true);
    if (t.end_radius > 0.0) {
        let end = tube_end(t, n, v);
        spec += area_form_factor(fit.minv, end, true);
        diff += area_form_factor(flat, end, true);
    }
    let shine = min(spec, 1.0) * (f0 * fit.lobe.x + (vec3<f32>(1.0) - f0) * fit.lobe.y) * (vec3<f32>(1.0) + recovered);
    diff = min(diff, 1.0) * window;
    let light = lights[k].color_shadow.rgb;
    return vec4<f32>(light * (diffuse * diff + shine * window), skin_luma(light * diffuse) * diff);
}
