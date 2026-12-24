#include "frame.wgsl"
#include "lit_pass.wgsl"
#include "material.wgsl"
#include "mesh.wgsl"
#include "prior_wind.wgsl"

struct MotionOut {
    @builtin(position) @invariant clip: vec4<f32>,
    @location(0) previous: vec4<f32>,
    @location(1) uv: vec2<f32>,
    @location(2) alpha: f32,
    @location(3) @interpolate(flat) fade: f32,
#ifdef TROGON_VERTEX_EXTRA
#ifndef MORPHED
    @location(4) uv1: vec2<f32>,
#endif
#endif
};

@vertex fn vs_main(raw:VSIn,
#ifdef SKINNED
                   @location(13) prior:vec2<f32>,
#else
                   @location(10) a:vec4<f32>, @location(11) b:vec4<f32>,
                   @location(12) c:vec4<f32>, @location(13) d:vec4<f32>,
#endif
#ifdef TROGON_VERTEX_EXTRA
#ifndef MORPHED
                   // Morphed, every location is taken: the alpha test
                   // then reads UV set 0 and no vertex colour.
                   @location(15) extra:vec4<u32>,
#endif
#endif
#ifdef STREAM_MOTION
                   @location(15) prior_position:vec3<f32>,
#endif
                   ) -> MotionOut {
#ifdef MORPHED
    let in = morph(raw);
    var last = raw;
    last.morphs = raw.probe; // Motion has no reflection probe.
    var before = morph(last);
#else
    let in = impostor(raw, frame.view_proj);
    var before = in;
#ifdef STREAM_MOTION
    before.pos = prior_position;
#endif
#endif
#ifdef SKINNED
    let model = joints[u32(prior.y)];
    before.palette = u32(prior.x);
#else
    let model = mat4x4<f32>(a,b,c,d);
#endif
    before.m0 = model[0];
    before.m1 = model[1];
    before.m2 = model[2];
    before.m3 = model[3];
    var v:MotionOut;
    v.clip=clip_position(in);
    let old_world = model_of(before)*vec4<f32>(before.pos,1.0);
    var old_place = prior_wind_position(old_world,before.pos.y,before.uv.y,material.wind_bend);
    if (material.push.x > 0.0 && frame.grass_info.z != 0u) {
        old_place += vec4<f32>(grass_lean(grass_at(old_world.xz,frame.grass_prior.xy).zw,before.pos.y*length(model_of(before)[1].xyz)),0.0);
    }
    v.previous=frame.motion_previous*old_place;
    v.uv=in.uv;
    v.alpha=in.color.a;
#ifdef TROGON_VERTEX_EXTRA
#ifndef MORPHED
    v.uv1=extra_uv1(extra);
    v.alpha*=extra_color(extra).a;
#endif
#endif
    v.fade=in.fade;
    return v;
}

// XY is current-to-previous displacement in stable NDC. Z is expected
// reverse depth there. W distinguishes valid, untracked and new parts.
@fragment fn fs_main(v:MotionOut) -> @location(0) vec4<f32> {
#ifdef TROGON_VERTEX_EXTRA
#ifndef MORPHED
    let uv = material_uv(v.uv,v.uv1,0u);
#else
    let uv = v.uv;
#endif
#else
    let uv = v.uv;
#endif
    let alpha = material.base_color.a*v.alpha*material_alpha(uv);
    if (material.alpha.z>0.5 && alpha<material.alpha.x) || cell_hidden(v.clip.xy,v.fade) {discard;}
    // Very faint coverage leaves the opaque surface in control.
    if (material.alpha.z<0.0 && alpha<0.25) {discard;}
    let tag = select(1.0,clamp(sqrt(v.clip.z),0.0001,0.999),material.alpha.z<0.0);
#ifdef WEIGHTED_MOTION
    let coverage = clamp(alpha,0.0,1.0);
    let density = -log(max(1.0-coverage,0.00001));
    if v.previous.w<=0.0 {return vec4<f32>(0.0,0.0,density,0.0);}
#else
    // A newly visible pane still seeds its own depth for the next frame.
    if v.previous.w<=0.0 {return vec4<f32>(0.0,0.0,0.0,-tag);}
#endif
    let old=v.previous.xyz/v.previous.w;
    let now=v.clip.xy*frame.viewport.zw*vec2<f32>(2.0,-2.0)+vec2<f32>(-1.0,1.0)-frame.temporal_jitter.xy;
#ifdef WEIGHTED_MOTION
    return vec4<f32>((old.xy-now)*coverage,density,coverage);
#else
    return vec4<f32>(old.xy-now,old.z,tag);
#endif
}
