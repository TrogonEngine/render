// Hair thinner than a pixel (gfx.ShaderFuzz). lit_vertex.wgsl made it wide
// enough to hit pixels and put what it really covers in the colour's alpha.
#include "coverage.wgsl"
#include "pbr.wgsl"
#include "fog.wgsl"

@fragment
fn fs_main(in: LitOut) ->
#ifdef TROGON_SAMPLE_COVERAGE
    CoveredColor {
#else
    @location(0) vec4<f32> {
#endif
    let n = normalize(in.normal);
    let axis = normalize(in.tangent.xyz);
    let v = normalize(frame.camera_pos.xyz-in.world);
    let pigment = material.base_color.rgb*in.color.rgb;
    let rough = clamp(material.params.y,0.1,1.0);
    let f0 = vec3<f32>(0.0465);
    let view_dist = -(frame.view*vec4<f32>(in.world,1.0)).z;
    let spin = shadow_spin(in.clip.xy);

    var ambient = textureSampleLevel(env_irradiance,clamp_sampler,n,0,0.0).rgb*frame.env.x;
    if (frame.gi_min.w > 0.5) {
        let out = max(max(frame.gi_min.xyz-in.world,in.world-frame.gi_max.xyz),vec3<f32>(0.0));
        let inside = clamp(1.0-length(out)*2.0,0.0,1.0);
        if (inside > 0.0) { ambient = mix(ambient,gi_irradiance(in.world,n),inside); }
    }
    var color = ambient*pigment;
#ifndef NO_DIRECT
    let l = -frame.sun_dir.xyz;
    let visible = sun_shadow(in.world,n,view_dist,spin);
    color += strand_light(axis,v,l,frame.sun_color.rgb*visible,pigment,f0,rough);
    var layers: Layers;
    layers.strand = true;
    layers.axis = axis;
    color = clustered_lobes(vec4<f32>(color,0.0),in.clip.xy,view_dist,in.world,n,v,pigment,f0,rough,spin,vec4<f32>(0.0),layers).rgb;
#endif
    if (frame.fog.x > 0.0) {
        let ray = in.world-frame.camera_pos.xyz;
        let dir = normalize(ray);
        color = mix(color,fog_light(dir),fog_cover(dir,length(ray)));
    }
    let across = max(0.0,1.0-in.uv.y*in.uv.y)*1.5;
    return material_color(color,clamp(in.color.a*material.base_color.a*across,0.0,1.0),0xffffffffu);
}
