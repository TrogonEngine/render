// Project a confirmed surface into both depth buffers. The previous HDR
// image has not yet been overwritten by this frame's opaque pass. History
// coordinates use the viewport, which may be smaller than its allocation.
fn ray_history_uv(p: vec3<f32>) -> vec3<f32> {
    let clip = frame.view_proj * vec4<f32>(p,1.0);
    if (clip.w<=0.0) { return vec3<f32>(0.0); }
    let ndc = clip.xyz/clip.w;
    let scale = vec2<f32>(0.5,-0.5);
    let uv = ndc.xy*scale+0.5;
    if (any(abs(ndc.xy)>=vec2<f32>(1.0))) { return vec3<f32>(0.0); }
    let z = textureLoad(rt_depth,vec2<i32>(uv*frame.viewport.xy),0);
    if (abs(z-ndc.z)>0.015*ndc.z) { return vec3<f32>(0.0); }
    let prev = frame.temporal_clip*vec4<f32>(ndc.xy-frame.temporal_jitter.xy,ndc.z,1.0);
    if (prev.w<=0.0 || prev.z<=0.0) { return vec3<f32>(0.0); }
    let old = prev.xyz/prev.w;
    let oldUV = (old.xy+frame.temporal_jitter.zw)*scale+0.5;
    let edge = min(oldUV,1.0-oldUV);
    let trust = smoothstep(0.0,0.065,min(edge.x,edge.y));
    if (trust<=0.0) { return vec3<f32>(0.0); }
    let depthUV = select(oldUV,old.xy*scale+0.5,frame.temporal_upscale!=0u);
    if (any(depthUV<vec2<f32>(0.0)) || any(depthUV>=vec2<f32>(1.0))) {return vec3<f32>(0.0);}
    let a = textureLoad(rt_previous_depth,vec2<i32>(depthUV*frame.output_size.xy),0).a;
    if (abs(a*a-old.z)>0.015*old.z) { return vec3<f32>(0.0); }
    return vec3<f32>(oldUV*frame.viewport.xy*frame.target_size.zw,trust);
}

// Keep the ray result near screen edges and during lighting changes.
// Screen samples recover full material detail omitted by the hit shader.
fn ray_screen_color(p: vec3<f32>, current: vec3<f32>) -> vec3<f32> {
    let old = ray_history_uv(p);
    if (old.z<=0.0) {return current;}
    let screen = textureSampleLevel(rt_previous_hdr,rt_sampler,old.xy,0.0).rgb;
    let delta = length(current-screen)/(0.03+length(current)+length(screen));
    let trust = old.z*(1.0-smoothstep(0.2,0.65,delta));
    return mix(current,screen,0.8*trust);
}

// Accumulate only through a matching receiver. A newly uncovered mirror,
// a changed emitter or an altered coverage mask discards the old estimate.
fn ray_filter(p: vec3<f32>, current: vec4<f32>, rough: f32) -> vec4<f32> {
    let old = ray_history_uv(p);
    if (old.z<=0.0) { return current; }
    let prior = textureSampleLevel(rt_previous_refl,rt_sampler,old.xy,0.0);
    if (abs(prior.a-current.a)>0.1) {return current;}
    let delta = length(prior.rgb-current.rgb)/(0.02+length(prior.rgb)+length(current.rgb));
    let trust = old.z*(1.0-smoothstep(0.12,0.55,delta));
    let weight = frame.temporal_weight*trust*smoothstep(0.04,0.24,rough);
    return vec4<f32>(mix(current.rgb,prior.rgb,weight),current.a);
}

struct RaySurface {
    color: vec3<f32>,
    mirror: vec3<f32>,
    normal: vec3<f32>,
};

fn shade_ray(hit: Hit, hp: vec3<f32>, rd: vec3<f32>) -> RaySurface {
    var hn = hit_normal(hit);
    if (dot(hn, rd) > 0.0) { hn = -hn; }
    let albedo = rt_instances[hit.inst].albedo.rgb * ray_map(hit,7u,1u) * surface_color(hit).rgb;
    let to_sun = -frame.sun_dir.xyz;
    var lit = 0.0;
    let nl = dot(hn, to_sun);
    if (nl > 0.0) {
        lit = nl * cloud_visibility(hp) * visibility(hp + hn * 0.01, normalize(to_sun), RT_FAR, false);
    }
    var light = frame.sun_color.rgb * lit + reflected_ambient(hp, hn);
    for (var k = 0u; k < frame.ray_light_count; k++) {
        light += reflected_local(k, hp, hn, -rd);
    }
    let emission = rt_instances[hit.inst].emission;
    let mr = ray_map(hit,9u,2u);
    let metallic = emission.w * mr.b;
    let color = emission.rgb * ray_map(hit,8u,16u) + albedo * (1.0 - metallic) * light;
    let gloss = 1.0-smoothstep(0.05,0.25,rt_instances[hit.inst].albedo.w*mr.g);
    return RaySurface(color,albedo*(metallic*gloss),hn);
}
