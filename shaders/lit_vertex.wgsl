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
};

@vertex
fn vs_main(
#ifdef MORPHED
    raw: VSIn,
#else
    in: VSIn,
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
    out.probe = in.probe;
    return out;
}
