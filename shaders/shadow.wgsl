// Shadow-map casters (god3.shadow): depth only, from one light's view.
// Feature key: ALPHA_MASK.
#include "frame.wgsl"
#include "shadow_pass.wgsl"
#include "material.wgsl"
#include "mesh.wgsl"

struct ShadowOut {
    @location(6) @interpolate(flat) fade: f32,
    @builtin(position) clip: vec4<f32>,
    @location(0) uv: vec2<f32>,
    @location(1) color: vec4<f32>,
#ifdef TROGON_VERTEX_EXTRA
    @location(2) uv1: vec2<f32>,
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
) -> ShadowOut {
#ifdef MORPHED
    let in = morph(raw);
#endif
    var out: ShadowOut;
    out.clip = shadow.view_proj * world_position(in);
    if (shadow.tile.z > 0.0) {
        let side = shadow.tile.z / shadow.tile.w;
        let center = (shadow.tile.xy + vec2<f32>(0.5 * shadow.tile.z)) * (2.0 / shadow.tile.w) - vec2<f32>(1.0);
        out.clip = vec4<f32>(out.clip.xy * side + vec2<f32>(center.x, -center.y) * out.clip.w, out.clip.zw);
    }
    out.fade = in.fade;
    out.uv = in.uv;
    out.color = in.color;
#ifdef TROGON_VERTEX_EXTRA
    out.uv1 = extra_uv1(extra);
    out.color *= extra_color(extra);
#endif
    return out;
}

@fragment
fn fs_mask(in: ShadowOut) {
#ifdef TROGON_VERTEX_EXTRA
    let uv = material_uv(in.uv, in.uv1, 0u);
#else
    let uv = in.uv;
#endif
    let a = material.base_color.a * in.color.a * textureSample(base_color_tex, material_sampler, uv).a;
    // A caster can straddle a page edge. Clip to this page even for opaque draws.
    if (shadow.tile.z > 0.0 && (any(in.clip.xy < shadow.tile.xy) ||
        any(in.clip.xy >= shadow.tile.xy + vec2<f32>(shadow.tile.z)))) {
        discard;
    }
    if ((material.alpha.z > 0.5 && a < material.alpha.x) || cell_hidden(in.clip.xy, in.fade)) {
        discard;
    }
}
