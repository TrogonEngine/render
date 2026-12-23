// Shadow-map casters (god3.shadow): depth only, from one light's view.
// The CABLE variant measures the wire against a shadow texel.
#include "frame.wgsl"
#include "shadow_pass.wgsl"
#include "material.wgsl"
#include "mesh.wgsl"
#ifdef CABLE
#include "cable_coverage.wgsl"
#endif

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
#ifdef CABLE
    // Work in the light's square projection before placement in the atlas.
    // Differentiating xy/w along the tangent also handles off-axis point
    // and spot lights, where the two endpoints have different depths.
    let model = model_of(in);
    let axis = model * vec4<f32>(in.normal,0.0);
    let clip = shadow.view_proj * (model * vec4<f32>(in.pos,1.0));
    let tangent = shadow.view_proj * axis;
    let slope = tangent.xy * clip.w - clip.xy * tangent.w;
    let normal = vec2<f32>(-slope.y,slope.x) * inverseSqrt(max(dot(slope,slope),1e-20));
    // Pull the projected line's plane back into world space. Its normal
    // length converts the actual radius to a clip offset at constant depth.
    let w = select(clip.w,1e-7,abs(clip.w)<1e-7);
    let plane = vec4<f32>(normal,0.0,-dot(normal,clip.xy)/w);
    let scale = max(length((transpose(shadow.view_proj)*plane).xyz),1e-10);
    let size = select(1.0/frame.shadow.x,shadow.tile.z,shadow.tile.z>0.0);
    let radius = in.uv.y * length(axis.xyz);
    let distance = in.uv.x * (radius + 2.0*abs(w)/(scale*size));
    out.clip = clip + vec4<f32>(normal*(distance*scale),0.0,0.0);
    out.uv = vec2<f32>(distance,radius);
#else
    out.clip = shadow.view_proj * world_position(in);
    out.uv = in.uv;
#endif
    if (shadow.tile.z > 0.0) {
        let side = shadow.tile.z / shadow.tile.w;
        let center = (shadow.tile.xy + vec2<f32>(0.5 * shadow.tile.z)) * (2.0 / shadow.tile.w) - vec2<f32>(1.0);
        out.clip = vec4<f32>(out.clip.xy * side + vec2<f32>(center.x, -center.y) * out.clip.w, out.clip.zw);
    }
    out.fade = in.fade;
    out.color = in.color;
#ifdef TROGON_VERTEX_EXTRA
    out.uv1 = extra_uv1(extra);
    out.color *= extra_color(extra);
#endif
    return out;
}

@fragment
fn fs_mask(in: ShadowOut) {
#ifdef CABLE
    // A depth map stores a single blocker per texel. Distribute fractional
    // edges across neighbouring texels in a fixed pattern local to the page.
    let a = cable_coverage(in.uv) * clamp(material.base_color.a*in.color.a,0.0,1.0);
    if a <= cell_rank(floor(in.clip.xy-shadow.tile.xy)) { discard; }
#else
#ifdef TROGON_VERTEX_EXTRA
    let uv = material_uv(in.uv, in.uv1, 0u);
#else
    let uv = in.uv;
#endif
    // Paged shadows also run this fragment stage for opaque geometry.
    // Stable stratified thresholds in shadow texels. Depth-dependent phase
    // avoids aligned holes in overlapping transparent sheets.
    if (abs(material.alpha.z) > 0.5) {
        let a = material.base_color.a * in.color.a * textureSample(base_color_tex, material_sampler, uv).a;
        if (material.alpha.z < 0.0) {
            let phase = fract(in.clip.z * 241.0);
            let r = fract(52.9829189 * fract(dot(floor(in.clip.xy),vec2<f32>(0.06711056,0.00583715))) + phase);
            if (a <= r) { discard; }
        } else if (a < material.alpha.x) { discard; }
    }
#endif
    // A caster can straddle a page edge. Clip to this page even for opaque draws.
    if (shadow.tile.z > 0.0 && (any(in.clip.xy < shadow.tile.xy) ||
        any(in.clip.xy >= shadow.tile.xy + vec2<f32>(shadow.tile.z)))) {
        discard;
    }
    if (cell_hidden(in.clip.xy, in.fade)) {
        discard;
    }
}
