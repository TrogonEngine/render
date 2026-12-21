// The built-in surface shader (god3.pbr): metallic-roughness PBR with one
// sun (cascaded soft shadows and contact shadows), up to 1,024 clustered
// point and spot lights with fixed or paged shadows,
// image-based lighting from the sky or a box-projected room
// probe, emission, and screen-space ambient occlusion. It writes linear
// HDR.
//
// Feature keys: UNLIT, NORMAL_MAP, ALPHA_MASK.
#include "lit_vertex.wgsl"
#include "coverage.wgsl"
#include "optical_weight.wgsl"
#include "pbr.wgsl"
#include "fog.wgsl"

fn surface_fog(rgb: vec3<f32>, world: vec3<f32>) -> vec3<f32> {
    if (material.alpha.z >= 0.0 || frame.fog.x <= 0.0) { return rgb; }
    let ray = world - frame.camera_pos.xyz;
    let dir = normalize(ray);
    return mix(rgb, fog_light(dir), fog_cover(dir, length(ray)));
}
#ifdef SURFACE_DECALS
#include "surface_decals.wgsl"
#endif

@fragment
fn fs_main(in: LitOut) ->
#ifdef TROGON_SAMPLE_COVERAGE
    CoveredColor {
#else
    @location(0) vec4<f32> {
#endif
    // Every implicit-LOD sample comes first, in uniform control flow.
#ifdef VIRTUAL_BASE_COLOR
    let base_tex = virtual_base_color(lit_uv(in, 0u));
    let mr_tex = vec4<f32>(1.0);
#else
    let base_tex = textureSample(base_color_tex, material_sampler, lit_uv(in, 0u));
    let mr_tex = textureSample(metal_rough_tex, material_sampler, lit_uv(in, 1u));
#endif
    let normal_texel = textureSample(normal_tex, material_sampler, lit_uv(in, 2u));
    let occ_tex = textureSample(occlusion_tex, material_sampler, lit_uv(in, 3u));
    let emissive_tex_c = textureSample(emissive_tex, material_sampler, lit_uv(in, 4u));

    // Derivatives must run before any masked fragment discards. The
    // variance of a linear slope over a one-pixel box is slope² / 12.
#ifdef SURFACE_DECALS
    let dx = dpdx(in.world);
    let dy = dpdy(in.world);
#endif
    let geometric = normalize(in.normal);
    let nx = dpdx(geometric);
    let ny = dpdy(geometric);
    var variance = (dot(nx, nx) + dot(ny, ny)) / 12.0;
    let base = material.base_color * in.color * base_tex;
    let opacity = select(1.0, clamp(base.a, 0.0, 1.0), material.alpha.z < 0.0);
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
    let b = cross(n, t) * in.tangent.w;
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
        let gx = vec2<f32>(dot(box.inv0.xyz, dx), -dot(box.inv1.xyz, dx));
        let gy = vec2<f32>(dot(box.inv0.xyz, dy), -dot(box.inv1.xyz, dy));
        let footprint = max(abs(gx), abs(gy));
        let uv = vec2<f32>(local.x + 0.5, 0.5 - local.y);
        let paint = coating.base_color * box.tint * textureSampleGrad(coating_base, material_sampler,
                coating_uv(uv, footprint, textureDimensions(coating_base)), gx, gy);
        let weight = fade * clamp(paint.a, 0.0, 1.0);
        if (weight <= 0.0) { continue; }
        let channels = u32(box.params.w);
        if ((channels & 1u) != 0u) {
            albedo = mix(albedo, paint.rgb, weight);
        }
        if ((channels & 2u) != 0u) {
            var tn = textureSampleGrad(coating_normal, material_sampler,
                coating_uv(uv, footprint, textureDimensions(coating_normal)), gx, gy).xyz * 2.0 - vec3<f32>(1.0);
            if (coating.alpha.y > 0.5) {
                tn.z = sqrt(max(0.0, 1.0 - dot(tn.xy, tn.xy)));
            }
            let right = normalize(box.inv0.xyz);
            let tangent = right - geometric * dot(geometric, right);
            if (dot(tangent, tangent) > 0.00001) {
                let axis = normalize(tangent);
                let up = cross(geometric, axis) * sign(dot(cross(geometric, axis), box.inv1.xyz));
                let painted = normalize((axis * tn.x + up * tn.y) * coating.params.z + geometric * max(tn.z, 0.05));
                let result = mix(n, painted, weight);
                if (dot(result, result) > 0.00001) { n = normalize(result); }
            }
        }
        if ((channels & 12u) != 0u) {
            let mr = textureSampleGrad(coating_mr, material_sampler,
                coating_uv(uv, footprint, textureDimensions(coating_mr)), gx, gy);
            if ((channels & 4u) != 0u) {
                metallic = mix(metallic, clamp(coating.params.x * mr.b, 0.0, 1.0), weight);
            }
            if ((channels & 8u) != 0u) {
                raw = mix(raw, clamp(coating.params.y * mr.g, 0.045, 1.0), weight);
            }
        }
        if ((channels & 16u) != 0u) {
            let ao = textureSampleGrad(coating_ao, material_sampler,
                coating_uv(uv, footprint, textureDimensions(coating_ao)), gx, gy).r;
            occlusion = mix(occlusion, mix(1.0, ao, coating.params.w), weight);
        }
        if ((channels & 32u) != 0u) {
            let glow = textureSampleGrad(coating_glow, material_sampler,
                coating_uv(uv, footprint, textureDimensions(coating_glow)), gx, gy).rgb;
            emission = mix(emission, coating.emissive.rgb * glow, weight);
        }
    }
#else
    let metallic = clamp(material.params.x * mr_tex.b, 0.0, 1.0);
    let raw = clamp(material.params.y * mr_tex.g, 0.045, 1.0);
    let albedo = base.rgb;
    let occlusion = mix(1.0, occ_tex.r, material.params.w);
    let emission = material.emissive.rgb * emissive_tex_c.rgb;
#endif
    // Add variance in squared GGX width (alpha = roughness²).
    let alpha = raw * raw;
    var rough = raw;
    if (game_filters() && variance > 0.0) {
        rough = sqrt(sqrt(min(1.0, alpha * alpha + min(variance, 0.18))));
    }
    var layers: Layers;
    layers.finish = material.surface;
    if (layers.finish.y != 0.0) {
        var axis = in.tangent.xyz - n * dot(in.tangent.xyz,n);
        if (dot(axis,axis) < 1e-6) {
            axis = cross(n, select(vec3<f32>(0,1,0), vec3<f32>(1,0,0), abs(n.y) > 0.9));
        }
        layers.axis = normalize(axis);
    }
    if (material.subsurface.w > 0.0) {
        // Integrate the two exponential tails of the normalized diffusion
        // profile beyond this slab. Split diffuse energy between its sides.
        let width = select(0.001, material.transmission.w, material.transmission.w > 0.0);
        let depth = width / max(material.subsurface.rgb, vec3<f32>(1e-9));
        layers.transmission = 0.25 * exp(-depth) + 0.75 * exp(-depth / 3.0);
    }
    rough = mix(rough, min(rough, 0.12), layers.finish.x);
    var cover_color=albedo;
    var cover_metal=metallic;
    if (any(frame.climate.xyz>vec3<f32>(0.0)) && material.alpha.z>=0.0) {
        let slope=smoothstep(0.12,0.94,geometric.y);
        let drift=in.world.xz+frame.wind_phase.xy;
        let pockets=sin(drift.x*1.7+cos(drift.y*1.1))+sin(drift.y*3.2+drift.x*0.7);
        let pooling=smoothstep(0.6,1.1,frame.climate.z+pockets*0.27)*smoothstep(0.91,1.0,geometric.y);
        let snow=clamp(frame.climate.y*slope*(1.0+0.22*pockets),0.0,1.0);
        layers.finish.x=max(layers.finish.x,max(pooling,frame.climate.x*(0.2+0.56*slope)))*(1.0-snow);
        cover_color=mix(albedo,vec3<f32>(0.81,0.87,0.96),snow);
        cover_metal=metallic*(1.0-snow);
        rough=mix(rough,0.82,snow);
        rough=mix(rough,0.075,layers.finish.x);
    }
    let diffuse = cover_color * ((1.0 - cover_metal) * (1.0 - 0.45 * layers.finish.x));
    let f0 = mix(vec3<f32>(0.04), cover_color, cover_metal);
    let screen = select(screen_shadows(in.clip.xy), vec2<f32>(1.0), material.alpha.z < 0.0);
    let occ = occlusion * screen.x;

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
            ambient = gi_irradiance(in.world, n);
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
    let irr = textureSampleLevel(env_irradiance, clamp_sampler, n, layer, 0.0).rgb;
    color = color + mix(irr * intensity, ambient, inside) * diffuse * occ;

    // Image-based reflections: split-sum specular, from the instance's room
    // probe (box-projected) or the sky (layer 0).
    var reflected = textureSampleLevel(env_specular, clamp_sampler, spec_dir, layer, rough * frame.env.z).rgb * intensity * occ;
    if (frame.soft.w > 0.5 && material.alpha.z >= 0.0) {
        // A traced mirror reflection (radiance, already lit and occluded;
        // alpha is how much of the pixel's rays hit), faded out as the
        // surface roughens.
        let rt_refl = textureSampleLevel(rt_reflections, clamp_sampler, target_uv(in.clip.xy), 0.0);
        if (rt_refl.a > 0.01) {
            let gloss = clamp(1.0 - rough * 2.0, 0.0, 1.0);
            reflected = mix(reflected, rt_refl.rgb / rt_refl.a, rt_refl.a * gloss * gloss);
        }
    }
    let nv = clamp(dot(n, v), 0.0, 1.0);
    let ab = textureSampleLevel(brdf_lut, clamp_sampler, vec2<f32>(nv, rough), 0.0).rg;
    color = color + reflected * (f0 * ab.x + ab.y);

    let view_dist = -(frame.view * vec4<f32>(in.world, 1.0)).z;
    let spin = shadow_spin(in.clip.xy);
    let sun_l = -frame.sun_dir.xyz;
    if (material.subsurface.w > 0.0 || dot(n, sun_l) > select(0.0, -0.5, material.scatter.w > 0.0)) {
        let sun_vis = sun_shadow(in.world, n, view_dist, spin) * screen.y;
        color = color + shade_scatter(n, v, sun_l, frame.sun_color.rgb * sun_vis, diffuse, f0, rough, material.scatter, layers);
    }
    let cl = clusters[cluster_of(in.clip.xy, view_dist)];
    var left=select(1024u,frame.pixel_lights,frame.pixel_lights>0u);
    for (var words = cl.y; words != 0u && left>0u; words = words & (words - 1u)) {
        let word = firstTrailingBit(words);
        for (var bits = light_index[cl.x + word]; bits != 0u && left>0u; bits = bits & (bits - 1u)) {
            left--;
            let k = word * 32u + firstTrailingBit(bits);
            color = color + point_light(k, in.world, n, v, diffuse, f0, rough, spin, material.scatter, layers);
        }
    }
    // Thin dielectric. Sample the same environment as the specular lobe,
    // using Snell's law and a Schlick split at the front interface.
    let ior = material.alpha.w;
    if (ior >= 1.0) {
        let face = select(-n, n, dot(n,v) >= 0.0);
        let cosine = abs(dot(face, v));
        let eta = 1.0 / ior;
        var through = -eta*v + (eta*cosine - sqrt(max(0.0, 1.0 - eta*eta*(1.0 - cosine*cosine)))) * face;
        let path = material.transmission.w / max(0.05, abs(dot(face, through)));
        let exit_position = in.world + through * path;
        if (layer > 0) {
            through = box_project(in.world, through, frame.probes[in.probe - 1u]);
        }
        var transmitted = textureSampleLevel(env_specular, clamp_sampler, through, layer, rough * frame.env.z).rgb * intensity;
        if (path > 0.0 && frame.camera_pos.w < 0.5) {
            let projected = frame.view_proj * vec4<f32>(exit_position, 1.0);
            let uv = projected.xy / max(projected.w, 0.00001) * vec2<f32>(0.5, -0.5) + vec2<f32>(0.5);
            if (projected.w > 0.0 && all(uv >= vec2<f32>(0.0)) && all(uv < vec2<f32>(1.0))) {
                // Fetch colour and depth together so a nearer object's colour
                // cannot bleed through a depth discontinuity.
                let scene = textureLoad(rt_reflections, vec2<i32>(uv * frame.viewport.xy), 0);
                if (scene.a < in.clip.z) { transmitted = scene.rgb; }
            }
        }
        transmitted *= exp(-material.transmission.rgb * path);
        let f = (ior - 1.0) / (ior + 1.0);
        let fresnel = f*f + (1.0 - f*f)*pow(1.0-clamp(cosine,0.0,1.0),5.0);
        color = emission + mix(transmitted * albedo, reflected, fresnel);
    }
    // The smooth dielectric coating attenuates the base as it reflects.
    if (material.emissive.w > 0.0) {
        let coat = textureSampleLevel(env_specular, clamp_sampler, spec_dir, layer, 0.0).rgb * intensity;
        let coat_nv = select(nv, min(1.0, abs(dot(n, v))), ior >= 1.0);
        let weight = material.emissive.w * (0.04 + 0.96 * pow(1.0-coat_nv,5.0));
        color = mix(color, coat, weight);
    }
    color = surface_fog(color, in.world);
    if (frame.optical_blend != 0u && material.alpha.z < 0.0) {
        let optical = optical_weight(color, opacity);
        return material_color(optical.rgb, optical.a, mask);
    }
    return material_color(color, opacity, mask);
#endif
}
