#include "frame.wgsl"
#include "lit_pass.wgsl"
#include "material.wgsl"
#include "mesh.wgsl"

struct LitOut {
    @location(6) @interpolate(flat) fade: f32,
    @builtin(position) @invariant clip: vec4<f32>,
    @location(0) world: vec3<f32>,
    @location(1) normal: vec3<f32>,
    @location(2) uv: vec2<f32>,
    @location(3) tangent: vec4<f32>,
    @location(4) color: vec4<f32>,
    @location(5) @interpolate(flat) probe: u32,
#ifdef TROGON_VERTEX_EXTRA
    @location(7) uv1: vec2<f32>,
#endif
};

// lit_uv is the UV set the material's texture slot samples (see
// material_uv); a mesh without a second set has only the first.
fn lit_uv(in: LitOut, slot: u32) -> vec2<f32> {
#ifdef TROGON_VERTEX_EXTRA
    return material_uv(in.uv, in.uv1, slot);
#else
    return in.uv;
#endif
}

@vertex
fn vs_main(
#ifdef MORPHED
    raw: VSIn,
#else
    in: VSIn,
#endif
#ifdef TROGON_VERTEX_EXTRA
    @location(13) extra: vec4<u32>,
#endif
) -> LitOut {
#ifdef MORPHED
    let in = morph(raw);
#endif
    let model = model_of(in);
    var out: LitOut;
    out.clip = clip_position(in);
    out.world = world_position(in).xyz;
    let surface = surface_normal(model,in.normal);
    out.normal = surface.xyz;
    out.tangent = vec4<f32>((model * vec4<f32>(in.tangent.xyz, 0.0)).xyz, in.tangent.w*surface.w);
    out.fade = in.fade;
    out.uv = in.uv;
    out.color = in.color;
#ifdef TROGON_VERTEX_EXTRA
    // COLOR_0 multiplies the base colour, as the instance colour does.
    out.uv1 = extra_uv1(extra);
    out.color *= extra_color(extra);
#endif
    out.probe = in.probe;
    return out;
}
