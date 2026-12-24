// The built-in surface shader (god3.pbr): metallic-roughness PBR with one
// sun (cascaded soft shadows and contact shadows), up to 1,024 clustered
// point and spot lights with fixed or paged shadows,
// image-based lighting from the sky or a box-projected room
// probe, emission, and screen-space ambient occlusion. It writes linear
// HDR.
//
// Feature keys: UNLIT, NORMAL_MAP, ALPHA_MASK, THIN_GLASS, and for traced
// lighting (path_trace.go) SURFACE_BUFFER, which writes the material instead
// of light, EMISSION_ONLY and NO_DIRECT. DISPERSION splits white light in
// glass (dispersion.wgsl), and DEEP_HAIR lets strands shade each other
// (hair_volume.wgsl).
#include "lit_vertex.wgsl"
#include "coverage.wgsl"
#include "optical_weight.wgsl"
#include "pbr.wgsl"
#include "thin_film.wgsl"
#include "pixel_gi_sample.wgsl"
#include "character.wgsl"
#include "fog.wgsl"
#ifdef SURFACE_BUFFER
#include "surface_buffer.wgsl"
#endif

#ifdef TROGON_LIGHT_EXTRAS
#include "air_media.wgsl"
#endif

fn surface_fog(clear: vec3<f32>, world: vec3<f32>) -> vec3<f32> {
    var rgb = clear;
#ifdef TROGON_LIGHT_EXTRAS
    if (material.alpha.z < 0.0) { rgb = in_air(rgb, 1.0, world); }
#endif
    if (material.alpha.z >= 0.0) { return rgb; }
    if (frame.fog.x > 0.0) {
        let ray = world - frame.camera_pos.xyz;
        let dir = normalize(ray);
        rgb = mix(rgb, fog_light(dir), fog_cover(dir, length(ray)));
    }
#ifdef TROGON_LIGHT_EXTRAS
    rgb = in_volumes(rgb, 1.0, world);
#endif
    return rgb;
}
#ifdef SURFACE_DECALS
#include "surface_decals.wgsl"
#endif
#ifdef DISPERSION
#include "dispersion.wgsl"
#endif

#include "rain_ripples.wgsl"
#include "ground.wgsl"

#ifdef CABLE
#include "cable_coverage.wgsl"
#endif

// @surface_helpers
@fragment
fn fs_main(in: LitOut) ->
#ifdef TROGON_SAMPLE_COVERAGE
    CoveredColor {
#else
    @location(0) vec4<f32> {
#endif
#ifdef TROGON_LIGHT_EXTRAS
    surface_unshared = in.unshared;
#endif
    // @surface_uv
    // Every implicit-LOD sample comes first, in uniform control flow.
#ifdef VIRTUAL_BASE_COLOR
    let base_tex = virtual_base_color(lit_uv(in, 0u));
#ifdef VIRTUAL_DETAIL
    let detail_sample = textureSampleLevel(normal_tex, material_sampler, virtual_coords(lit_uv(in, 0u)), 0.0);
    let detail_xy = detail_sample.xy * 2.0 - vec2<f32>(1.0);
    let normal_texel = vec4<f32>(detail_sample.xy, 0.5+0.5*sqrt(max(0.0,1.0-dot(detail_xy,detail_xy))),1.0);
    let mr_tex = vec4<f32>(1.0,detail_sample.zw,1.0);
#else
    let mr_tex = vec4<f32>(1.0);
#endif
#else
#ifdef NEURAL_BASE_COLOR
    let base_uv = lit_uv(in, 0u);
    var base_tex = neural_base_color(base_uv);
    if (material.uv_sets.w & 8u) != 0u {
        base_tex.a = material_alpha(base_uv);
    }
#else
    var base_tex = textureSample(base_color_tex, material_sampler, lit_uv(in, 0u));
    let iris_depth = f32(material.uv_sets.w >> 16u) / 65535.0;
    if iris_depth > 0.0 {
        let uv = lit_uv(in,0u);
        let eye = iris_uv(uv,in.normal,in.tangent,in.world,iris_depth);
        base_tex = textureSampleGrad(base_color_tex,material_sampler,eye,dpdx(uv),dpdy(uv));
    }
#endif
    let mr_tex = textureSample(metal_rough_tex, material_sampler, lit_uv(in, 1u));
#endif
#ifndef VIRTUAL_DETAIL
    let normal_texel = textureSample(normal_tex, material_sampler, lit_uv(in, 2u));
#endif
    let occ_tex = textureSample(occlusion_tex, material_sampler, lit_uv(in, 3u));
    let emissive_tex_c = textureSample(emissive_tex, material_sampler, lit_uv(in, 4u));

    // Derivatives must run before any masked fragment discards. The
    // variance of a linear slope over a one-pixel box is slope² / 12.
#ifdef SURFACE_DECALS
    let dx = dpdx(in.world);
    let dy = dpdy(in.world);
#endif
    // A thin surface presents its other side to a camera behind it.
    // Use the eye vector so mirrored captures and negative scales agree.
    let side = select(1.0, -1.0, material.uv_sets.z != 0u && dot(in.normal, frame.camera_pos.xyz-in.world) < 0.0);
    let geometric = normalize(in.normal)*side;
    let strand = (material.uv_sets.w & 4u) != 0u;
    var fibre_axis = vec3<f32>(0.0);
    if strand {
        fibre_axis = strand_axis(in.world,in.uv,in.tangent.xyz);
    }
    let nx = dpdx(geometric);
    let ny = dpdy(geometric);
    var variance = (dot(nx, nx) + dot(ny, ny)) / 12.0;
    let base = material.base_color * in.color * base_tex;
#ifdef CABLE
    var opacity = clamp(base.a,0.0,1.0)*cable_coverage(in.uv);
#else
    let opacity = select(1.0, clamp(base.a, 0.0, 1.0), material.alpha.z < 0.0);
#endif
    var mask = cell_coverage(in.clip.xy, in.fade);
#ifdef ALPHA_MASK
    mask &= cutout_coverage(base.a, material.alpha.x);
#endif
    if mask == 0u { discard; }
#ifdef UNLIT
    let unlit = surface_fog(base.rgb, in.world);
    if (frame.optical_blend != 0u && material.alpha.z < 0.0) {
        let optical = optical_weight(unlit, opacity);
        return material_color(optical.rgb, optical.a, mask);
    }
    return material_color(unlit, opacity, mask);
#else
    var n = geometric;
#ifdef NORMAL_MAP
    let t = normalize(in.tangent.xyz - n * dot(n, in.tangent.xyz));
    let b = cross(n, t) * (in.tangent.w * side);
    var tn = normal_texel.xyz * 2.0 - vec3<f32>(1.0);
    if (material.alpha.y > 1.5 || (game_filters() && material.alpha.y > 0.5)) {
        tn.z = sqrt(max(0.0, 1.0 - dot(tn.xy, tn.xy)));
    }
    // Linear RGB mips store the mean normal. Unit vectors have variance
    // 1 - |mean|². Ignore the quantization error of an 8-bit unit vector.
    let strength = material.params.z;
    variance += max(0.0, 1.0 - dot(tn, tn) - 0.014) * strength * strength;
    tn = vec3<f32>(tn.xy * strength, tn.z);
    if (dot(tn, tn) < 0.0001) {
        tn = vec3<f32>(0.0, 0.0, 1.0);
    }
    n = normalize(t * tn.x + b * tn.y + n * tn.z);
#endif
#ifdef SURFACE_DECALS
    var metallic = clamp(material.params.x * mr_tex.b, 0.0, 1.0);
    var albedo = base.rgb;
    var emission = material.emissive.rgb * emissive_tex_c.rgb;
    var occlusion = mix(1.0, occ_tex.r, material.params.w);
    var raw = clamp(material.params.y * mr_tex.g, 0.045, 1.0);
    // Composite material inputs, before anti-aliasing and lighting. Use
    // the receiver's geometric normal for projection, even under overlaps.
    let at = vec4<f32>(in.world, 1.0);
    for (var i = 0u; i < projections.count; i = i + 1u) {
        let box = projections.boxes[i];
#ifdef EXCLUDE_RESTRICTED
        if (box.params.z > 0.5) { continue; }
#endif
        let local = vec3<f32>(dot(box.inv0, at), dot(box.inv1, at), dot(box.inv2, at));
        if (any(abs(local) > vec3<f32>(0.5))) { continue; }
        let fade = clamp((dot(geometric, normalize(box.inv2.xyz)) - box.params.x) * box.params.y, 0.0, 1.0);
        if (fade <= 0.0) { continue; }
        let gx = box.region.zw * vec2<f32>(dot(box.inv0.xyz, dx), -dot(box.inv1.xyz, dx));
        let gy = box.region.zw * vec2<f32>(dot(box.inv0.xyz, dy), -dot(box.inv1.xyz, dy));
        let footprint = max(abs(gx), abs(gy));
        let uv = vec2<f32>(local.x + 0.5, 0.5 - local.y);
        let paint = box.tint * textureSampleGrad(coating_base, material_sampler,
                coating_uv(uv, box.region, footprint, textureDimensions(coating_base)), gx, gy);
        let weight = fade * clamp(paint.a, 0.0, 1.0);
        if (weight <= 0.0) { continue; }
        let channels = u32(box.params.w);
        if ((channels & 1u) != 0u) {
            albedo = mix(albedo, paint.rgb, weight);
        }
        if ((channels & 2u) != 0u) {
            var tn = textureSampleGrad(coating_normal, material_sampler,
                coating_uv(uv, box.region, footprint, textureDimensions(coating_normal)), gx, gy).xyz * 2.0 - vec3<f32>(1.0);
            if (box.glow.w > 0.5) {
                tn.z = sqrt(max(0.0, 1.0 - dot(tn.xy, tn.xy)));
            }
            let right = normalize(box.inv0.xyz);
            let tangent = right - geometric * dot(geometric, right);
            if (dot(tangent, tangent) > 0.00001) {
                let axis = normalize(tangent);
                let up = cross(geometric, axis) * sign(dot(cross(geometric, axis), box.inv1.xyz));
                let painted = normalize((axis * tn.x + up * tn.y) * box.factors.z + geometric * max(tn.z, 0.05));
                let result = mix(n, painted, weight);
                if (dot(result, result) > 0.00001) { n = normalize(result); }
            }
        }
        if ((channels & 12u) != 0u) {
            let mr = textureSampleGrad(coating_mr, material_sampler,
                coating_uv(uv, box.region, footprint, textureDimensions(coating_mr)), gx, gy);
            if ((channels & 4u) != 0u) {
                metallic = mix(metallic, clamp(box.factors.x * mr.b, 0.0, 1.0), weight);
            }
            if ((channels & 8u) != 0u) {
                raw = mix(raw, clamp(box.factors.y * mr.g, 0.045, 1.0), weight);
            }
        }
        if ((channels & 16u) != 0u) {
            let ao = textureSampleGrad(coating_ao, material_sampler,
                coating_uv(uv, box.region, footprint, textureDimensions(coating_ao)), gx, gy).r;
            occlusion = mix(occlusion, mix(1.0, ao, box.factors.w), weight);
        }
        if ((channels & 32u) != 0u) {
            let glow = textureSampleGrad(coating_glow, material_sampler,
                coating_uv(uv, box.region, footprint, textureDimensions(coating_glow)), gx, gy).rgb;
            emission = mix(emission, box.glow.rgb * glow, weight);
        }
    }
#else
    var metallic = clamp(material.params.x * mr_tex.b, 0.0, 1.0);
    var raw = clamp(material.params.y * mr_tex.g, 0.045, 1.0);
    var albedo = base.rgb;
    let occlusion = mix(1.0, occ_tex.r, material.params.w);
    var emission = material.emissive.rgb * emissive_tex_c.rgb;
#endif
    var layers: Layers;
    layers.strand = strand;
    layers.finish = material.surface;
    layers.fibre = material.fibre;
    let coat_maps = select(vec3<f32>(1.0), occ_tex.gba, (material.uv_sets.w & 1u) != 0u);
    let glass_maps = select(vec2<f32>(1.0), mr_tex.ra, (material.uv_sets.w & 2u) != 0u);
    layers.finish.w *= coat_maps.x;
    let coat_roughness = material.coating.z * coat_maps.y;
    layers.coat_alpha = max(0.04, coat_roughness * coat_roughness);
    let dielectric_f0 = material.dielectric.rgb * coat_maps.z;
    let thickness = material.transmission.w * glass_maps.y;
    var weather_exposure = 1.0;
    // @surface_graph
    // Add variance in squared GGX width (alpha = roughness²).
    let alpha = raw * raw;
    var rough = raw;
    if (game_filters() && variance > 0.0) {
        rough = sqrt(sqrt(min(1.0, alpha * alpha + min(variance, 0.18))));
    }
    if strand {
        layers.axis = fibre_axis;
    } else if (layers.finish.y != 0.0) {
        var axis = in.tangent.xyz - n * dot(in.tangent.xyz,n);
        if (dot(axis,axis) < 1e-6) {
            axis = cross(n, select(vec3<f32>(0,1,0), vec3<f32>(1,0,0), abs(n.y) > 0.9));
        }
        let tangent_dir = normalize(axis);
        layers.axis = tangent_dir * material.coating.x +
            cross(n, tangent_dir) * (material.coating.y * in.tangent.w * side);
    }
    if (material.subsurface.w > 0.0) {
        // Integrate the two exponential tails of the normalized diffusion
        // profile beyond this slab. Split diffuse energy between its sides.
        let width = select(0.001, thickness, thickness > 0.0);
        let depth = width / max(material.subsurface.rgb, vec3<f32>(1e-9));
        layers.transmission = 0.25 * exp(-depth) + 0.75 * exp(-depth / 3.0);
    }
    rough = mix(rough, min(rough, 0.12), layers.finish.x);
    var cover_color=albedo;
    var cover_metal=metallic;
    let local_ground = sample_ground(in.world.xz);
    var coverage_weather = frame.climate.xyz;
    var rain_rate = max(frame.water_light.y,storm_at(in.world.xz).y);
    var sun_focus = 1.0;
    if local_ground.water.y>=0.0 && abs(local_ground.water.x-in.world.y)<0.18 {
        let pool = smoothstep(0.0004,0.006,local_ground.water.y);
        coverage_weather = vec3<f32>(local_ground.film.xy,pool);
        rain_rate *= local_ground.film.w;
        sun_focus = mix(1.0,clamp(local_ground.water.z,0.0,5.0),smoothstep(0.002,0.025,local_ground.water.y));
    }
    var standing_water=0.0;
    if (weather_exposure>0.0 && any(coverage_weather.xyz>vec3<f32>(0.0)) && material.alpha.z>=0.0) {
        let slope=smoothstep(0.12,0.94,geometric.y);
        let drift=in.world.xz+frame.wind_phase.xy;
        let flatness=smoothstep(0.91,1.0,geometric.y);
        // Use a fixed horizontal field for depressions. A rotated second
        // octave breaks up the grid without moving the water as rain falls.
        var pockets=0.0;
        if (coverage_weather.y>0.0 || (coverage_weather.z>0.0 && flatness>0.0)) {
            let low=drift*vec2<f32>(0.84,1.08)+vec2<f32>(3.21,7.4);
            let mid=vec2<f32>(low.x*2.24-low.y*1.62,low.y*2.24+low.x*1.62);
            pockets=3.6*(fog_noise3(vec3<f32>(low,0.0))-0.5)+1.54*(fog_noise3(vec3<f32>(mid,0.0))-0.5);
        }
        var pooling=0.0;
        let snow=weather_exposure*clamp(coverage_weather.y*slope*(1.0+0.22*pockets),0.0,1.0);
        if (coverage_weather.z>0.0 && flatness>0.0) {
            // Break up the waterline. Submerged grit contributes less to the
            // surface normal than exposed grout at the rim of each puddle.
            let fine = fog_noise3(vec3<f32>(drift*10.3,0.0))-0.5;
            // Retain water in the material's occluded cavities as the exposed
            // surface drains. Smooth metal sheds most of this local film.
            let cavity = clamp(1.0 - occlusion, 0.0, 1.0) * (1.0-metallic);
            let cover = smoothstep(0.56,0.9,coverage_weather.z+pockets*0.23+fine*0.21+0.15*cavity);
            pooling = weather_exposure * flatness * cover * smoothstep(0.0,0.18,coverage_weather.z);
            let dist = distance(in.world,frame.camera_pos.xyz);
            let film = pooling*(1.0-snow);
            standing_water = film*smoothstep(0.985,0.9995,geometric.y)*(1.0-metallic);
            if (film > 0.0) {
                var slope_xz=vec2<f32>(0.0);
                if (rain_rate > 0.0 && dist < 13.0) {
                    let t = frame.climate.w;
                    let a = drop_slope(drift*2.08,t*1.25);
                    let b = drop_slope(drift*2.62+vec2<f32>(2.72,0.18),t*1.5);
                    slope_xz = (a+b)*(0.074*rain_rate*(1.0-smoothstep(5.0,13.0,dist)));
                }
                n = normalize(mix(n,geometric,film*0.87)+vec3<f32>(slope_xz.x,0.0,slope_xz.y)*film);
            }
        }
        // A thin film on porous stone remains rougher than a standing pool.
        let retention = clamp((1.0-occlusion)*rough*(1.0-metallic),0.0,1.0);
        let damp = weather_exposure*coverage_weather.x*min(1.0,0.2+0.56*slope+0.24*retention);
        layers.finish.x=max(layers.finish.x,max(pooling,damp))*(1.0-snow);
        cover_color=mix(albedo,vec3<f32>(0.81,0.87,0.96),snow);
        cover_metal=metallic*(1.0-snow);
        rough=mix(rough,0.82,snow);
        rough=mix(rough,mix(min(rough,0.19),0.075,pooling),layers.finish.x);
    }
    let diffuse = cover_color * ((1.0 - cover_metal) * (1.0 - 0.45 * layers.finish.x));
    var f0 = mix(dielectric_f0, cover_color, cover_metal);
    if (material.film.x > 0.0) {
        f0 = film_f0(min(1.0, abs(dot(n, normalize(frame.camera_pos.xyz - in.world)))), f0, material.film);
    }
    let screen = select(screen_shadows(in.clip.xy), vec2<f32>(1.0), material.alpha.z < 0.0);
    let occ = occlusion * screen.x;
    var indirect_n=n;
    if frame.soft.z>1.5 && frame.soft.w<0.5 && material.alpha.z>=0.0 && screen.x<0.999 {
        let xy=textureSampleLevel(ao_map,clamp_sampler,target_uv(in.clip.xy),0.0).ba*2.0-1.0;
        let bent=vec3<f32>(xy,sqrt(max(0.0,1.0-dot(xy,xy))));
        let world_bent=(vec4<f32>(bent,0.0)*frame.view).xyz;
        indirect_n=normalize(mix(n,world_bent,0.45*(1.0-screen.x)));
    }

#ifdef SURFACE_BUFFER
    let traced_material = surface_pack(cover_color * (1.0 - 0.45 * layers.finish.x * (1.0 - cover_metal)), n, rough, cover_metal);
    return material_color(traced_material.rgb, traced_material.a, mask);
#else
#ifdef EMISSION_ONLY
    return material_color(emission, opacity, mask);
#else
#ifdef DEEP_HAIR
    hair_find(in.world);
#endif
    // From here on each step adds its light before the next one starts, and
    // computes what it needs itself. GPUs with few registers otherwise build
    // the shader half as wide.
    var color = emission;

    // Diffuse light from the environment, or inside a baked irradiance
    // volume, from it (it holds the sky as the scene occludes it, bounced
    // light and emissive surfaces); faded over half a metre at its edge.
    var ambient = vec3<f32>(0.0);
    var inside = 0.0;
    if (frame.gi_min.w > 0.5) {
        let out = max(max(frame.gi_min.xyz - in.world, in.world - frame.gi_max.xyz), vec3<f32>(0.0));
        inside = clamp(1.0 - length(out) * 2.0, 0.0, 1.0);
        if (inside > 0.0) {
            ambient = gi_irradiance(in.world, indirect_n);
        }
    }
    let v = normalize(frame.camera_pos.xyz - in.world);
    var intensity = frame.env.x;
    var spec_dir = reflected_direction(-v, n);
    var layer = 0;
    if (in.probe > 0u && frame.camera_pos.w < 0.5) {
        let p = frame.probes[in.probe - 1u];
        spec_dir = box_project(in.world, spec_dir, p);
        layer = i32(p.box_min_layer.w);
        intensity = intensity * p.center_intensity.w;
    }
    let irr = textureSampleLevel(env_irradiance, clamp_sampler, indirect_n, layer, 0.0).rgb;
    var traced = vec4<f32>(0.0);
    if (frame.soft.w > 1.5 && material.alpha.z >= 0.0) {
        traced = pixel_indirect(in.clip.xy, n);
    }
    // @surface_indirect
    // Traced light already contains large-scale occlusion.
    let ambience = mix(irr * intensity * screen.x, ambient * gi_occlusion(screen.x), inside);
#ifdef DEEP_HAIR
    let covered = exp(-hair_depth.y*(vec3<f32>(1.0)-hair_albedo(diffuse)));
    let indirect = mix(ambience, traced.rgb, traced.a) * occlusion * diffuse * covered;
#else
    let indirect = mix(ambience, traced.rgb, traced.a) * occlusion * diffuse;
#endif
    color = color + indirect;
    var diffuse_energy = skin_luma(indirect);

    // Image-based reflections: split-sum specular, from the instance's room
    // probe (box-projected) or the sky (layer 0).
    var reflected = textureSampleLevel(env_specular, clamp_sampler, spec_dir, layer, rough * frame.env.z).rgb * intensity * occ;
    if (traced.a > 0.0) {
        reflected *= mix(1.0, traced_openness(traced.rgb, irr * intensity), traced.a);
    }
#ifdef DEEP_HAIR
    reflected *= exp(-hair_depth.y);
#endif
#ifdef THIN_GLASS
    // A parallel pane with negligible lateral displacement transmits the
    // framebuffer directly. Sum the two interfaces and internal bounces:
    // F + (1-F)^2 F / (1-F^2) = 2F/(1+F). Alpha still controls coverage.
    let eta = material.alpha.w;
    let r = (eta - 1.0) / (eta + 1.0);
    let edge = 1.0 - min(1.0, abs(dot(n,v)));
    let f = select(0.0, r*r + (1.0-r*r)*pow(edge,5.0), eta > 1.0);
    var share = vec3<f32>(2.0*f / (1.0+f));
    if (material.film.x > 0.0) {
        // The film covers one face, or is the whole pane at an IOR of 1.
        let front = film_fresnel(1.0 - edge, vec3<f32>(r*r), material.film);
        let past = vec3<f32>(1.0) - front;
        share = mix(share, front + past*past*f / (vec3<f32>(1.0) - front*f), material.film.x);
    }
    let most = max(max(share.r, share.g), max(share.b, 1e-6));
    let coverage = opacity * most;
    let pane = surface_fog(reflected * albedo * (share / most), in.world);
    if (frame.optical_blend != 0u) {
        let optical = optical_weight(pane, coverage);
        return material_color(optical.rgb, optical.a, mask);
    }
    return material_color(pane, coverage, mask);
#else
    if (frame.soft.w > 0.5 && material.alpha.z >= 0.0) {
        // A traced mirror reflection (radiance, already lit and occluded;
        // alpha is how much of the pixel's rays hit), faded out as the
        // surface roughens.
        let rt_refl = traced_reflection(in.clip.xy);
        if (rt_refl.a > 0.01) {
            let gloss = 1.0 - smoothstep(0.05, 0.75, rough);
            reflected = mix(reflected, rt_refl.rgb / rt_refl.a, rt_refl.a * gloss);
        }
    }
    let nv = clamp(dot(n, v), 0.0, 1.0);
    let ab = textureSampleLevel(brdf_lut, clamp_sampler, vec2<f32>(nv, rough), 0.0).rg;
    layers.recovered = recovered_specular(f0, ab);
    color = color + reflected * (f0 * ab.x + ab.y) * (vec3<f32>(1.0) + layers.recovered);

#ifndef NO_DIRECT
    let view_dist = -(frame.view * vec4<f32>(in.world, 1.0)).z;
    let spin = shadow_spin(in.clip.xy);
#ifdef TROGON_LIGHT_EXTRAS
    sun_focus *= sun_channel();
#endif
    let sun_l = -frame.sun_dir.xyz;
    if (strand || material.subsurface.w > 0.0 || dot(n, sun_l) > select(0.0, -0.5, material.scatter.w > 0.0)) {
        // Bias towards the lit side of the actual surface, independent
        // of the small variations in a normal map.
        let bias_normal = select(-geometric, geometric, dot(geometric, sun_l) >= 0.0);
        // An impostor is a flat picture, and so is its shadow: look for the
        // sun from outside the object, or one would cut through the other.
        // The bake measured how much the object shades itself.
        let picture = (material.uv_sets.w & 16u) != 0u;
#ifdef DEEP_HAIR
        hair_tau = hair_depth.x;
        let lift = hair_exit(sun_l);
        // Contact shadows see solid hair.
        let own = select(screen.y, 1.0, hair_home.w > 0.0);
#else
        let lift = select(0.0, length(in.tangent.xyz), picture);
        let own = screen.y * select(1.0, occ_tex.a, picture && frame.sun_dir.w >= 0.5);
#endif
        let sun_vis = sun_shadow(in.world + sun_l*lift, bias_normal, view_dist, spin) * own;
        let direct = shade_scatter(n, v, sun_l, frame.sun_color.rgb * (sun_vis*sun_focus), diffuse, f0, rough, material.scatter, layers);
        color += direct.rgb;
        diffuse_energy += direct.w;
    }
#ifdef TROGON_LIGHT_EXTRAS
    let moon_l = -frame.moon_dir.xyz;
    if (strand || material.subsurface.w > 0.0 || dot(n, moon_l) > select(0.0, -0.5, material.scatter.w > 0.0)) {
        let side = select(-geometric, geometric, dot(geometric, moon_l) >= 0.0);
#ifdef DEEP_HAIR
        hair_tau = hair_depth.z;
        let moon = moon_light(in.world+moon_l*hair_exit(moon_l), side, view_dist, spin);
#else
        let moon = moon_light(in.world, side, view_dist, spin);
#endif
        if (any(moon > vec3<f32>(0.0))) {
            let direct = shade_scatter(n, v, moon_l, moon, diffuse, f0, rough, material.scatter, layers);
            color += direct.rgb;
            diffuse_energy += direct.w;
        }
    }
#endif
    let local = clustered_lobes(vec4<f32>(color,diffuse_energy), in.clip.xy, view_dist, in.world, n, v, diffuse, f0, rough, spin, material.scatter, layers);
    color = local.rgb;
    diffuse_energy = local.w;
#endif
    // Thin dielectric. Sample the same environment as the specular lobe,
    // using Snell's law and a Schlick split at the front interface.
    let ior = material.alpha.w;
    if (ior >= 1.0) {
        let face = select(-n, n, dot(n,v) >= 0.0);
        let cosine = abs(dot(face, v));
#ifdef DISPERSION
        let transmitted = dispersed(in.world, in.clip, v, face, ior, material.film.w, thickness, rough, layer, in.probe, intensity);
#else
        let eta = 1.0 / ior;
        var through = -eta*v + (eta*cosine - sqrt(max(0.0, 1.0 - eta*eta*(1.0 - cosine*cosine)))) * face;
        let path = thickness / max(0.05, abs(dot(face, through)));
        let exit_position = in.world + through * path;
        if (layer > 0) {
            through = box_project(in.world, through, frame.probes[in.probe - 1u]);
        }
        var transmitted = textureSampleLevel(env_specular, clamp_sampler, through, layer, rough * frame.env.z).rgb * intensity;
        if (path > 0.0 && frame.camera_pos.w < 0.5) {
            let projected = frame.view_proj * vec4<f32>(exit_position, 1.0);
            let uv = projected.xy / max(projected.w, 0.00001) * vec2<f32>(0.5, -0.5) + vec2<f32>(0.5);
            if (projected.w > 0.0 && all(uv >= vec2<f32>(0.0)) && all(uv < vec2<f32>(1.0))) {
                // Every tap reads the already composited panes and checks
                // reverse-Z independently. Rejected foreground and off-screen
                // taps keep their environment contribution. A rough slab
                // widens the bilinear footprint with projected optical path.
                let pixel = uv * frame.viewport.xy - vec2<f32>(0.5);
                let radius = min(8.0,rough*rough*path*abs(frame.proj[1].y)*frame.viewport.y*0.25/projected.w);
                // The smooth pane uses one bilinear footprint. Add four
                // offsets around the centre when the cone spans a pixel.
                let rings = select(1u,5u,radius>0.25);
                var filtered = vec3<f32>(0.0);
                for (var ring=0u; ring<rings; ring++) {
                    var centre = pixel;
                    var gain = 1.0;
                    if (rings>1u) {
                        let outer = 0.16*smoothstep(0.25,1.0,radius);
                        gain = 1.0-4.0*outer;
                        if (ring>0u) {
                            let q = ring-1u;
                            let offset = vec2<f32>(f32(q%2u),f32(q/2u))*2.0-vec2<f32>(1.0);
                            centre += offset*radius*0.70710678;
                            gain = outer;
                        }
                    }
                    let fraction = fract(centre);
                    for (var tap=0u; tap<4u; tap++) {
                        let corner = vec2<f32>(f32(tap%2u),f32(tap/2u));
                        let coord = floor(centre)+corner;
                        let w = mix(vec2<f32>(1.0)-fraction,fraction,corner);
                        var sample_rgb = transmitted;
                        if (all(coord>=vec2<f32>(0.0)) && all(coord<frame.viewport.xy)) {
                            let scene = textureLoad(rt_reflections,vec2<i32>(coord),0);
                            if (scene.a < in.clip.z) { sample_rgb=scene.rgb; }
                        }
                        filtered += sample_rgb*(w.x*w.y*gain);
                    }
                }
                transmitted=filtered;
            }
        }
        transmitted *= exp(-material.transmission.rgb * path);
#endif
        let f = (ior - 1.0) / (ior + 1.0);
        let glass_f0 = select(vec3<f32>(f*f) * coat_maps.z, dielectric_f0, material.coating.w > 0.5);
        var fresnel = f_schlick(glass_f0, clamp(cosine,0.0,1.0));
        if (material.film.x > 0.0) {
            fresnel = mix(fresnel, film_fresnel(clamp(cosine,0.0,1.0), glass_f0, material.film), material.film.x);
        }
        let glass_color = emission + mix(transmitted * albedo, reflected, fresnel);
        color = mix(color, glass_color, material.dielectric.w * glass_maps.x);
    }
    // The smooth dielectric coating attenuates the base as it reflects.
    if (layers.finish.w > 0.0) {
        let coat = textureSampleLevel(env_specular, clamp_sampler, spec_dir, layer, coat_roughness * frame.env.z).rgb * intensity;
        let coat_nv = select(nv, min(1.0, abs(dot(n, v))), ior >= 1.0);
        let weight = layers.finish.w * (0.04 + 0.96 * pow(1.0-coat_nv,5.0));
        color = mix(color, coat, weight);
        diffuse_energy *= 1.0-weight;
    }
    // @surface_style
    color = surface_fog(color, in.world);
#ifdef CABLE
    // Blending before the filmic shoulder washes out a dark line against
    // a bright background. For a shoulder x/(x+k), the equivalent blend
    // after tone mapping weights coverage by (background+k)/(surface+k).
    if frame.camera_pos.w<0.5 && opacity>0.0 && opacity<1.0 {
        let bg = textureLoad(rt_reflections,vec2<i32>(in.clip.xy),0).rgb;
        let luma = vec3<f32>(0.2126,0.7152,0.0722)*frame.env.y;
        let backlight = dot(bg,luma);
        let ratio = clamp((backlight+0.3)/(dot(color,luma)+0.3),1.0,6.0);
        let weight = mix(1.0,ratio,smoothstep(0.15,0.65,backlight));
        opacity = opacity*weight/mix(1.0,weight,opacity);
    }
#endif
    if (frame.optical_blend != 0u && material.alpha.z < 0.0) {
        let optical = optical_weight(color, opacity);
        return material_color(optical.rgb, optical.a, mask);
    }
    // Blended surfaces retain ordinary coverage. Tag opaque fragments
    // with their per-channel distances and the diffuse share of lighting.
    if frame.grade.w>0.5 && material.subsurface.w>0.0 && material.alpha.z>=0.0 && frame.camera_pos.w<0.5 {
        return material_color(color,skin_tag(material.subsurface.rgb,diffuse_energy,color),mask);
    }
    // Positive values above one carry a film mask in the main HDR target.
    // Preserve the normal alpha convention for probes and transparency.
    if frame.water_light.z>0.0 && standing_water>0.0 && frame.camera_pos.w<0.5 && frame.soft.w<0.5 {
        return material_color(color,1.0+standing_water,mask);
    }
    return material_color(color, opacity, mask);
#endif
#endif
#endif
#endif
}
