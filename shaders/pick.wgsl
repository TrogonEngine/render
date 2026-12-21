// RGB holds the original packet index plus one. Zero is background.
#include "frame.wgsl"
#include "lit_pass.wgsl"
#include "material.wgsl"
#include "mesh.wgsl"

struct PickOut {
    @location(6) @interpolate(flat) fade: f32,
    @builtin(position) @invariant clip: vec4<f32>,
    @location(0) uv: vec2<f32>,
    @location(1) color: vec4<f32>,
    @location(2) id: vec4<f32>,
#ifdef TROGON_VERTEX_EXTRA
    @location(3) uv1: vec2<f32>,
#endif
};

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
) -> PickOut {
#ifdef MORPHED
    let in = morph(raw);
#endif
    var out: PickOut;
    out.clip = clip_position(in);
    out.clip -= vec4<f32>(frame.temporal_jitter.xy*out.clip.w,0.0,0.0);
    out.fade = in.fade;
    out.uv = in.uv;
    out.color = in.color;
#ifdef TROGON_VERTEX_EXTRA
    out.uv1 = extra_uv1(extra);
    out.color *= extra_color(extra);
#endif
    // Picking has no reflection probe: the probe location holds the code.
    let code = in.probe;
    out.id = vec4<f32>(f32(code & 255u), f32((code >> 8u) & 255u), f32((code >> 16u) & 255u), 255.0) / 255.0;
    return out;
}

@fragment
fn fs_main(in: PickOut) -> @location(0) vec4<f32> {
    if (cell_hidden(in.clip.xy, in.fade)) { discard; }
    return in.id;
}

@fragment
fn fs_mask(in: PickOut) -> @location(0) vec4<f32> {
#ifdef TROGON_VERTEX_EXTRA
    let uv = material_uv(in.uv, in.uv1, 0u);
#else
    let uv = in.uv;
#endif
    let a = material.base_color.a * in.color.a * textureSample(base_color_tex, material_sampler, uv).a;
    if (a < select(material.alpha.x, 0.00001, material.alpha.z < 0.0)) {
        discard;
    }
    if (cell_hidden(in.clip.xy, in.fade)) { discard; }
    return in.id;
}
