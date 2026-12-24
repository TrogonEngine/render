#include "reflection_direction.wgsl"

// Only tagged horizontal films trace a ray. Work in projected coordinates:
// reverse Z is affine along the projected line, including on sloping views.
// Misses retain the lit material, its probe and its shadowed specular lobe.
fn puddle_reflection(uv: vec2<f32>, surface: vec3<f32>, focus: f32) -> vec3<f32> {
    let pixel = min(vec2<i32>(uv*frame.viewport.xy),vec2<i32>(frame.viewport.xy)-vec2<i32>(1));
    let film = clamp(textureLoad(hdr,pixel,0).a-1.0,0.0,1.0);
    if film<0.08 { return surface; }
    let depth = lens_depth(uv);
    let h = frame.inv_proj*lens_clip(uv,depth);
    if depth<=0.0 || h.w<=0.0 { return surface; }
    let pos = h.xyz/h.w;
    let incidence = normalize(pos);
    let up = frame.view[1].xyz;
    let nv = -dot(incidence,up);
    if nv<=0.015 || nv>=0.94 { return surface; }
    let direction = reflected_direction(incidence,up);
    let reach = min(36.0,(-pos.z-0.02)/max(direction.z,0.0001));
    let projected = frame.proj*vec4<f32>(pos+direction*reach,1.0);
    if projected.w<=0.0 || reach<0.1 { return surface; }
    let end = projected.xyz/projected.w*vec3<f32>(0.5,-0.5,1.0)+vec3<f32>(0.5,0.5,0.0);
    let start = vec3<f32>(uv,depth);
    let delta = end-start;
    let edge = select(uv,1.0-uv,delta.xy>vec2<f32>(0.0))/max(abs(delta.xy),vec2<f32>(1e-6));
    let step = delta*(min(1.0,min(edge.x,edge.y))/18.0);
    if length(step.xy*frame.viewport.xy)<0.3 { return surface; }
    var a = start;
    for (var i=1; i<=18; i++) {
        var b = start+step*f32(i);
        if lens_depth(b.xy)>b.z {
            // Refine the first depth crossing. Reject rays that jumped
            // behind a foreground object instead of touching its surface.
            for (var j=0; j<5; j++) {
                let mid = 0.5*(a+b);
                if lens_depth(mid.xy)>mid.z { b=mid; } else { a=mid; }
            }
            let gap = (lens_depth(b.xy)-b.z)/max(b.z,1e-6);
            let margin = min(b.xy,1.0-b.xy);
            let confidence = (1.0-smoothstep(0.012,0.055,gap))*smoothstep(0.0,0.065,min(margin.x,margin.y))
                           * smoothstep(1.0,5.0,length((b.xy-uv)*frame.viewport.xy));
            if confidence<=0.0 { return surface; }
            // A shallow pool stretches highlights vertically. Filter
            // across a narrow footprint to avoid flickering point lights.
            let tap = b.xy*frame.viewport.xy;
            let blur = vec2<f32>(0.3,0.7+1.6*(1.0-film));
            let hit = textureSampleLevel(hdr,post_sampler,target_uv(tap),0.0).rgb*0.50
                    + textureSampleLevel(hdr,post_sampler,target_uv(tap-blur),0.0).rgb*0.25
                    + textureSampleLevel(hdr,post_sampler,target_uv(tap+blur),0.0).rgb*0.25;
            let fresnel = 0.021 + 0.979*pow(1.0-nv,5.0);
            let weight = frame.water_light.z*film*confidence*focus*fresnel;
            return mix(surface,min(hit,vec3<f32>(7.0)),weight);
        }
        a=b;
    }
    return surface;
}
