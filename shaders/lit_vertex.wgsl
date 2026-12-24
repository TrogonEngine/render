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
#ifdef TROGON_LIGHT_EXTRAS
    @location(8) @interpolate(flat) unshared: u32, // the light channels it is not in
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
    raw: VSIn,
#ifdef TROGON_VERTEX_EXTRA
    @location(13) extra: vec4<u32>,
#endif
) -> LitOut {
#ifdef MORPHED
    let in = morph(raw);
#else
    let in = impostor(raw, frame.view_proj);
#endif
    let model = model_of(in);
    var out: LitOut;
#ifdef CABLE
    // Keep both sides at the same world position for lighting. Only the
    // rasterized strip needs an extra pixel to integrate edge coverage.
    let center = (model*vec4<f32>(in.pos,1.0)).xyz;
    let axis = (model*vec4<f32>(in.normal,0.0)).xyz;
    let radius = in.uv.y*length(axis);
    let facing = vec3<f32>(frame.view[0].z,frame.view[1].z,frame.view[2].z);
    let eye = select(facing,frame.camera_pos.xyz-center,abs(frame.proj[2].w)>0.0);
    let lateral = cross(axis,eye);
    let across = lateral*inverseSqrt(max(dot(lateral,lateral),1e-20));
    let clip = frame.view_proj*vec4<f32>(center,1.0);
    // Project the normal of the plane through the eye and the line.
    // Its screen gradient converts pixel distances to metres without
    // tilting the two sides to different depths near the frame edges.
    let focal = vec2<f32>(frame.proj[0].x,frame.proj[1].y)*frame.viewport.xy*0.5;
    let gradient = (frame.view*vec4<f32>(across,0.0)).xy/focal;
    let scale = max(length(gradient),1e-10);
    let pixel = abs(clip.w)*scale;
    let distance = in.uv.x*(radius+pixel);
    out.world = center;
    let offset = gradient*(distance/scale/scale)*2.0*frame.viewport.zw;
    out.clip = clip+vec4<f32>(offset,0.0,0.0);
    out.normal = cross(across,axis);
    out.tangent = vec4<f32>(axis,1.0);
    out.uv = vec2<f32>(distance,radius);
#else
    out.clip = clip_position(in);
    out.world = world_position(in).xyz;
    let surface = surface_normal(model,in.normal);
    out.normal = surface.xyz;
    out.tangent = vec4<f32>((model * vec4<f32>(in.tangent.xyz, 0.0)).xyz, in.tangent.w*surface.w);
    if (material.push.x > 0.0 && frame.grass_info.z != 0u) {
        let lean = grass_at((model * vec4<f32>(in.pos, 1.0)).xz, frame.grass_area.xy).xy;
        let height = in.pos.y * length(model[1].xyz);
        out.normal = grass_turn(out.normal, lean, height);
        out.tangent = vec4<f32>(grass_turn(out.tangent.xyz, lean, height), out.tangent.w);
    }
    out.uv = in.uv;
#endif
#ifdef FUZZ
    // Fine hair (gfx.ShaderFuzz): find the size of a pixel across the strip
    // as for a cable, and make the strip as wide as that.
    let along = normalize(out.tangent.xyz);
    let look = select(vec3<f32>(frame.view[0].z,frame.view[1].z,frame.view[2].z),frame.camera_pos.xyz-out.world,abs(frame.proj[2].w)>0.0);
    let beside = cross(along,look);
    let aside = beside*inverseSqrt(max(dot(beside,beside),1e-20));
    let lens = vec2<f32>(frame.proj[0].x,frame.proj[1].y)*frame.viewport.xy*0.5;
    let shift = (frame.view*vec4<f32>(aside,0.0)).xy/lens;
    let grade = max(length(shift),1e-10);
    let dot_size = max(abs(out.clip.w)*grade,1e-9);
    // One hair in k is left where a pixel is k times 0.4 mm (gfx.FuzzPixel).
    let kept = min(1.0,0.0004/dot_size)*(1.0-smoothstep(0.004,0.008,dot_size));
    let thin = abs(in.uv.y)*length((model*vec4<f32>(in.tangent.xyz,0.0)).xyz)*(1.0-0.7*in.uv.x);
    let wide = max(thin,0.6*dot_size);
    out.uv = vec2<f32>(in.uv.x,sign(in.uv.y));
    out.clip += vec4<f32>(shift*(out.uv.y*wide/grade/grade)*2.0*frame.viewport.zw,0.0,0.0);
    let covered = thin/wide/max(kept,1e-4)*clamp((1.15*kept-in.tangent.w)/max(0.15*kept,1e-6),0.0,1.0);
    if (in.tangent.w >= 1.15*kept) { out.clip = vec4<f32>(0.0,0.0,2.0,1.0); }
#endif
    out.fade = in.fade;
    out.color = in.color;
#ifdef FUZZ
    out.color.a *= covered;
#endif
#ifdef TROGON_VERTEX_EXTRA
    // COLOR_0 multiplies the base colour, as the instance colour does.
    out.uv1 = extra_uv1(extra);
    out.color *= extra_color(extra);
#endif
    out.probe = in.probe & 255u;
#ifdef TROGON_LIGHT_EXTRAS
    out.unshared = in.probe >> 24u;
#endif
    return out;
}
