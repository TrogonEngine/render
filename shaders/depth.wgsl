// The depth prepass (god3.depth): fills the view's depth before SSAO and
// the opaque pass. Its vertex shader computes depth exactly as the opaque
// one does. Feature key: ALPHA_MASK (discard like the material).
#include "frame.wgsl"
#include "lit_pass.wgsl"
#include "material.wgsl"
#include "mesh.wgsl"

struct DepthOut {
    @location(6) @interpolate(flat) fade: f32,
    @builtin(position) @invariant clip: vec4<f32>,
    @location(0) uv: vec2<f32>,
    @location(1) color: vec4<f32>,
};

@vertex
fn vs_main(
#ifdef MORPHED
    raw: VSIn,
#else
    in: VSIn,
#endif
) -> DepthOut {
#ifdef MORPHED
    let in = morph(raw);
#endif
    var out: DepthOut;
    out.clip = clip_position(in);
    out.fade = in.fade;
    out.uv = in.uv;
    out.color = in.color;
    return out;
}

@fragment
fn fs_mask(in: DepthOut) {
    let a = material.base_color.a * in.color.a * textureSample(base_color_tex, material_sampler, in.uv).a;
    if ((material.alpha.z > 0.5 && a < material.alpha.x) || cell_hidden(in.clip.xy, in.fade)) {
        discard;
    }
}
