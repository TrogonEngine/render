// The built-in opaque shader (god3.pbr): metallic-roughness PBR with one
// sun (cascaded soft shadows and contact shadows), up to 256 clustered
// point and spot lights (soft shadows from 12 slots: a spot takes one, a
// point light six cube faces), image-based lighting from the sky or a box-projected room
// probe, emission, and screen-space ambient occlusion. It writes linear
// HDR.
//
// Feature keys: UNLIT, NORMAL_MAP, ALPHA_MASK.
#include "frame.wgsl"
#include "lit_pass.wgsl"
#include "material.wgsl"
#include "mesh.wgsl"
#include "coverage.wgsl"
#include "pbr.wgsl"

struct LitOut {
    @location(6) @interpolate(flat) fade: f32,
    @builtin(position) @invariant clip: vec4<f32>,
    @location(0) world: vec3<f32>,
    @location(1) normal: vec3<f32>,
    @location(2) uv: vec2<f32>,
    @location(3) tangent: vec4<f32>,
    @location(4) color: vec4<f32>,
    @location(5) @interpolate(flat) probe: u32,
};

@vertex
fn vs_main(in: VSIn) -> LitOut {
    let model = model_of(in);
    var out: LitOut;
    out.clip = clip_position(in);
    out.world = world_position(in).xyz;
    let surface = surface_normal(model,in.normal);
    out.normal = surface.xyz;
    out.tangent = vec4<f32>((model * vec4<f32>(in.tangent.xyz, 0.0)).xyz, in.tangent.w*surface.w);
    out.fade = in.fade;
    out.uv = in.uv;
    out.color = in.color;
    out.probe = in.probe;
    return out;
}

// E(n)/pi from the irradiance volume at p: its probes' coefficients
// interpolated trilinearly (clamped to the box), evaluated at n.
fn gi_irradiance(p: vec3<f32>, n: vec3<f32>) -> vec3<f32> {
    let res = vec3<i32>(frame.gi_res.xyz);
    let ext = frame.gi_max.xyz - frame.gi_min.xyz;
    let top = vec3<f32>(max(res - vec3<i32>(1), vec3<i32>(0)));
    let g = clamp((p - frame.gi_min.xyz) / max(ext, vec3<f32>(1e-6)) * top, vec3<f32>(0.0), top);
    let i0 = min(vec3<i32>(floor(g)), max(res - vec3<i32>(2), vec3<i32>(0)));
    let f = g - vec3<f32>(i0);
    let i1 = min(i0 + vec3<i32>(1), res - vec3<i32>(1));
    var c0 = vec3<f32>(0.0);
    var c1 = vec3<f32>(0.0);
    var c2 = vec3<f32>(0.0);
    var c3 = vec3<f32>(0.0);
    for (var corner = 0; corner < 8; corner = corner + 1) {
        let bit = vec3<i32>(corner & 1, (corner >> 1u) & 1, (corner >> 2u) & 1);
        let at = select(i0, i1, bit == vec3<i32>(1));
        let wv = select(vec3<f32>(1.0) - f, f, bit == vec3<i32>(1));
        let w = wv.x * wv.y * wv.z;
        let k = u32(at.x + res.x * (at.y + res.y * at.z)) * 4u;
        c0 = c0 + gi_probes[k].rgb * w;
        c1 = c1 + gi_probes[k + 1u].rgb * w;
        c2 = c2 + gi_probes[k + 2u].rgb * w;
        c3 = c3 + gi_probes[k + 3u].rgb * w;
    }
    return max(vec3<f32>(0.0), 0.282095 * c0 + 0.488603 * (c1 * n.y + c2 * n.z + c3 * n.x));
}

@fragment
fn fs_main(in: LitOut) ->
#ifdef TROGON_SAMPLE_COVERAGE
    CoveredColor {
#else
    @location(0) vec4<f32> {
#endif
    // Every implicit-LOD sample comes first, in uniform control flow.
    let base_tex = textureSample(base_color_tex, material_sampler, in.uv);
    let mr_tex = textureSample(metal_rough_tex, material_sampler, in.uv);
    let normal_texel = textureSample(normal_tex, material_sampler, in.uv);
    let occ_tex = textureSample(occlusion_tex, material_sampler, in.uv);
    let emissive_tex_c = textureSample(emissive_tex, material_sampler, in.uv);

    // Derivatives must run before any masked fragment discards. The
    // variance of a linear slope over a one-pixel box is slope² / 12.
    let geometric = normalize(in.normal);
    let nx = dpdx(geometric);
    let ny = dpdy(geometric);
    var variance = (dot(nx, nx) + dot(ny, ny)) / 12.0;
    let base = material.base_color * in.color * base_tex;
    var mask = cell_coverage(in.clip.xy, in.fade);
#ifdef ALPHA_MASK
    mask &= cutout_coverage(base.a, material.alpha.x);
#endif
    if mask == 0u { discard; }
#ifdef UNLIT
    return covered_color(base.rgb, mask);
#else
    var n = geometric;
#ifdef NORMAL_MAP
    let t = normalize(in.tangent.xyz - n * dot(n, in.tangent.xyz));
    let b = cross(n, t) * in.tangent.w;
    var tn = normal_texel.xyz * 2.0 - vec3<f32>(1.0);
    if (material.alpha.y > 1.5 || (frame.cluster_z.z > 0.5 && material.alpha.y > 0.5)) {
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
    let v = normalize(frame.camera_pos.xyz - in.world);
    let metallic = clamp(material.params.x * mr_tex.b, 0.0, 1.0);
    // Add variance in squared GGX width (alpha = roughness²).
    let raw = clamp(material.params.y * mr_tex.g, 0.045, 1.0);
    let alpha = raw * raw;
    var rough = raw;
    if (frame.cluster_z.z > 0.5 && variance > 0.0) {
        rough = sqrt(sqrt(min(1.0, alpha * alpha + min(variance, 0.18))));
    }
    let diffuse = base.rgb * (1.0 - metallic);
    let f0 = mix(vec3<f32>(0.04), base.rgb, metallic);
    let view_dist = -(frame.view * vec4<f32>(in.world, 1.0)).z;

    var color = vec3<f32>(0.0);
    let screen = screen_shadows(in.clip.xy);
    let sun_l = -frame.sun_dir.xyz;
    if (dot(n, sun_l) > 0.0) {
        let sun_vis = sun_shadow(in.world, n, view_dist) * screen.y;
        color = color + shade(n, v, sun_l, frame.sun_color.rgb * sun_vis, diffuse, f0, rough);
    }
    let cl = clusters[cluster_of(in.clip.xy, view_dist)];
    for (var i = 0u; i < cl.y; i = i + 1u) {
        color = color + point_light(lights[light_index[cl.x + i]], in.world, n, v, diffuse, f0, rough);
    }

    // Image-based lighting: split-sum specular and irradiance, from the
    // instance's room probe (box-projected) or the sky (layer 0).
    let r = reflect(-v, n);
    var spec_dir = r;
    var layer = 0;
    var intensity = frame.env.x;
    if (in.probe > 0u && frame.camera_pos.w < 0.5) {
        let p = frame.probes[in.probe - 1u];
        spec_dir = box_project(in.world, r, p);
        layer = i32(p.box_min_layer.w);
        intensity = intensity * p.center_intensity.w;
    }
    let nv = clamp(dot(n, v), 0.0, 1.0);
    let pre = textureSampleLevel(env_specular, clamp_sampler, spec_dir, layer, rough * frame.env.z).rgb;
    let irr = textureSampleLevel(env_irradiance, clamp_sampler, n, layer, 0.0).rgb;
    let ab = textureSampleLevel(brdf_lut, clamp_sampler, vec2<f32>(nv, rough), 0.0).rg;
    let occ = mix(1.0, occ_tex.r, material.params.w) * screen.x;
    var reflected = pre * intensity * occ;
    let rt_refl = textureSampleLevel(rt_reflections, clamp_sampler, target_uv(in.clip.xy), 0.0);
    if (frame.soft.w > 0.5 && rt_refl.a > 0.01) {
        // A traced mirror reflection (radiance, already lit and occluded;
        // alpha is how much of the pixel's rays hit), faded out as the
        // surface roughens.
        let gloss = clamp(1.0 - rough * 2.0, 0.0, 1.0);
        reflected = mix(reflected, rt_refl.rgb / rt_refl.a, rt_refl.a * gloss * gloss);
    }
    // Diffuse light from the environment, or inside a baked irradiance
    // volume, from it (it holds the sky as the scene occludes it, bounced
    // light and emissive surfaces); faded over half a metre at its edge.
    var ambient = irr * intensity;
    if (frame.gi_min.w > 0.5) {
        let out = max(max(frame.gi_min.xyz - in.world, in.world - frame.gi_max.xyz), vec3<f32>(0.0));
        let inside = clamp(1.0 - length(out) * 2.0, 0.0, 1.0);
        if (inside > 0.0) {
            ambient = mix(ambient, gi_irradiance(in.world, n), inside);
        }
    }
    color = color + ambient * diffuse * occ + reflected * (f0 * ab.x + ab.y);
    color = color + material.emissive.rgb * emissive_tex_c.rgb;
    return covered_color(color, mask);
#endif
}
