// Draws each particle as a sphere: its nearest depth, or how thick it is.
#include "frame.wgsl"
#include "ao_pass.wgsl"
#include "liquid_pass.wgsl"
#include "liquid_look.wgsl"
#include "liquid_view.wgsl"
#include "liquid_share.wgsl"

struct LiquidSphere {
    @builtin(position) clip: vec4<f32>,
    @location(0) corner: vec2<f32>,
    @location(1) @interpolate(flat) center: vec4<f32>, // in view space; w radius
    @location(2) @interpolate(flat) foam: f32,
};

fn liquid_sphere(i: u32, at: vec4<f32>, grow: f32) -> LiquidSphere {
    var corners = array<vec2<f32>, 6>(vec2<f32>(-1.0, -1.0), vec2<f32>(1.0, -1.0), vec2<f32>(1.0, 1.0), vec2<f32>(-1.0, -1.0), vec2<f32>(1.0, 1.0), vec2<f32>(-1.0, 1.0));
    var out: LiquidSphere;
    if (at.w < 0.0) {
        out.clip = vec4<f32>(0.0, 0.0, -1.0, 1.0);
        return out;
    }
    let c = (frame.view * vec4<f32>(at.xyz, 1.0)).xyz;
    let share = liquid_share(at.w);
    let size = liquid.look.x * grow * mix(0.36, 1.0, share.y);
    out.corner = corners[i];
    out.center = vec4<f32>(c, size);
    out.foam = share.x;
    if (c.z > -LIQUID_NEAR - size) {
        out.clip = vec4<f32>(0.0, 0.0, -1.0, 1.0);
        return out;
    }
    let p = frame.proj * vec4<f32>(c + vec3<f32>(out.corner * size, 0.0), 1.0);
    out.clip = vec4<f32>(p.xy, 0.5 * p.w, p.w);
    return out;
}

@vertex
fn vs_near(@builtin(vertex_index) i: u32, @location(0) at: vec4<f32>) -> LiquidSphere {
    return liquid_sphere(i, at, 1.0);
}

@fragment
fn fs_near(in: LiquidSphere) -> @builtin(frag_depth) f32 {
    let r2 = dot(in.corner, in.corner);
    if (r2 > 1.0) { discard; }
    let away = -in.center.z - in.center.w * sqrt(1.0 - r2);
    if (away > liquid_away(vec2<i32>(in.clip.xy), textureLoad(scene_depth, vec2<i32>(in.clip.xy), 0))) { discard; }
    return LIQUID_NEAR / max(away, LIQUID_NEAR);
}

@vertex
fn vs_thick(@builtin(vertex_index) i: u32, @location(0) at: vec4<f32>) -> LiquidSphere {
    return liquid_sphere(i, at, 1.15);
}

@fragment
fn fs_thick(in: LiquidSphere) -> @location(0) vec4<f32> {
    let r2 = dot(in.corner, in.corner);
    if (r2 > 1.0) { discard; }
    // This picture has half the resolution.
    let pixel = vec2<i32>(in.clip.xy) * 2;
    if (-in.center.z - in.center.w > liquid_away(pixel, textureLoad(scene_depth, pixel, 0))) { discard; }
    let chord = 2.0 * in.center.w * sqrt(1.0 - r2) * liquid.look.y;
    return vec4<f32>(chord, chord * in.foam, 0.0, 0.0);
}
