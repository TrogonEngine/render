// Projected decals (god3.decal): draws a decal's box, finds the surface
// each of its pixels shows in the prepass depth, and shades the decal's
// material there with the scene's light. Feature keys: UNLIT, NORMAL_MAP, FILTER_RECEIVERS.
#include "frame.wgsl"
#include "lit_pass.wgsl"
#include "material.wgsl"
#include "pbr.wgsl"
#include "pixel_gi_sample.wgsl"
#include "decal_pass.wgsl"

struct DecalOut {
    @builtin(position) clip: vec4<f32>,
    @location(0) @interpolate(flat) inv0: vec4<f32>,
    @location(1) @interpolate(flat) inv1: vec4<f32>,
    @location(2) @interpolate(flat) inv2: vec4<f32>,
    @location(3) @interpolate(flat) color: vec4<f32>,
    @location(4) @interpolate(flat) params: vec4<f32>, // x cosine of the widest angle, y 1/fade, z room probe, w DecalChannels
};

@vertex
fn vs_main(@builtin(vertex_index) i: u32,
           @location(0) m0: vec4<f32>, @location(1) m1: vec4<f32>, @location(2) m2: vec4<f32>,
           @location(3) inv0: vec4<f32>, @location(4) inv1: vec4<f32>, @location(5) inv2: vec4<f32>,
           @location(6) color: vec4<f32>, @location(7) params: vec4<f32>) -> DecalOut {
    // Two triangles for each of the six faces, counterclockwise from outside.
    var quad = array<vec2<f32>, 6>(vec2<f32>(-0.5, -0.5), vec2<f32>(0.5, -0.5), vec2<f32>(0.5, 0.5),
        vec2<f32>(-0.5, -0.5), vec2<f32>(0.5, 0.5), vec2<f32>(-0.5, 0.5));
    let q = quad[i % 6u];
    let face = i / 6u;
    let side = select(-0.5, 0.5, face % 2u == 0u);
    var p = vec3<f32>(q.x * side * 2.0, q.y, side);
    if (face / 2u == 1u) { p = p.zxy; }
    if (face / 2u == 2u) { p = p.yzx; }
    let at = vec4<f32>(p, 1.0);
    var out: DecalOut;
    out.clip = frame.view_proj * vec4<f32>(dot(m0, at), dot(m1, at), dot(m2, at), 1.0);
    out.inv0 = inv0;
    out.inv1 = inv1;
    out.inv2 = inv2;
    out.color = color;
    out.params = params;
    return out;
}

// The depth at a pixel and the world position it shows there.
fn surface_at(px: vec2<i32>) -> vec4<f32> {
    let q = clamp(px, vec2<i32>(0), vec2<i32>(frame.viewport.xy) - vec2<i32>(1));
    let depth = textureLoad(decal_depth, q, 0);
    let uv = (vec2<f32>(px) + 0.5) * frame.viewport.zw;
    let at = frame.inv_view_proj * vec4<f32>(uv.x * 2.0 - 1.0, 1.0 - uv.y * 2.0, max(depth, 1e-7), 1.0);
    return vec4<f32>(at.xyz / at.w, depth);
}

fn depth_at(px: vec2<i32>) -> f32 {
    return textureLoad(decal_depth, clamp(px, vec2<i32>(0), vec2<i32>(frame.viewport.xy) - vec2<i32>(1)), 0);
}

// The step along the surface to the next pixel. Depth is linear across a
// flat surface, so the side whose two pixels lead to this one's depth is on
// the same surface, also where two surfaces meet.
fn surface_step(px: vec2<i32>, d: vec2<i32>, here: vec4<f32>) -> vec3<f32> {
    let next = surface_at(px + d);
    let last = surface_at(px - d);
    let ahead = abs(2.0 * next.w - depth_at(px + 2 * d) - here.w);
    let behind = abs(2.0 * last.w - depth_at(px - 2 * d) - here.w);
    if (ahead < behind) {
        return next.xyz - here.xyz;
    }
    return here.xyz - last.xyz;
}

@fragment
fn fs_main(in: DecalOut) -> @location(0) vec4<f32> {
    let px = vec2<i32>(in.clip.xy);
    let here = surface_at(px);
    if (here.w <= 0.0) {
        discard;
    }
#ifdef FILTER_RECEIVERS
    // Both passes use the same invariant clip positions and depth format.
    // Testing the nearest receiver against the original prepass keeps
    // excluded geometry opaque, including a character crossing a wall.
    if (textureLoad(receiver_depth, px, 0) != here.w) {
        discard;
    }
#endif
    let world = here.xyz;
    let at = vec4<f32>(world, 1.0);
    let local = vec3<f32>(dot(in.inv0, at), dot(in.inv1, at), dot(in.inv2, at));
    if (any(abs(local) > vec3<f32>(0.5))) {
        discard;
    }
    let dx = surface_step(px, vec2<i32>(1, 0), here);
    let dy = surface_step(px, vec2<i32>(0, 1), here);
    let v = normalize(frame.camera_pos.xyz - world);
    var n = normalize(cross(dy, dx));
    n = select(-n, n, dot(n, v) >= 0.0);
    // The rows of the inverse are the box's axes, scaled.
    let right = normalize(in.inv0.xyz);
    let top = normalize(in.inv1.xyz);
    let fade = clamp((dot(n, normalize(in.inv2.xyz)) - in.params.x) * in.params.y, 0.0, 1.0);

    let ux = vec2<f32>(dot(in.inv0.xyz, dx), -dot(in.inv1.xyz, dx));
    let uy = vec2<f32>(dot(in.inv0.xyz, dy), -dot(in.inv1.xyz, dy));
    // Materials repeat their textures: stay half a texel of the mip in use
    // inside, or the opposite edge would show.
    let texel = 1.0 / vec2<f32>(textureDimensions(base_color_tex));
    let inset = min(0.5 * max(texel, max(abs(ux), abs(uy))), vec2<f32>(0.5));
    let uv = clamp(vec2<f32>(local.x + 0.5, 0.5 - local.y), inset, 1.0 - inset);
    let channels = u32(in.params.w);
    let sampled = material.base_color * in.color * textureSampleGrad(base_color_tex, material_sampler, uv, ux, uy);
    let base = vec4<f32>(select(in.color.rgb, sampled.rgb, (channels & 1u) != 0u), sampled.a);
    let opacity = clamp(base.a, 0.0, 1.0) * fade;
    if (opacity <= 0.0) {
        discard;
    }
#ifdef UNLIT
    return vec4<f32>(base.rgb, opacity);
#else
    let mr = textureSampleGrad(metal_rough_tex, material_sampler, uv, ux, uy);
    let emissive = textureSampleGrad(emissive_tex, material_sampler, uv, ux, uy).rgb;
    let occ_tex = textureSampleGrad(occlusion_tex, material_sampler, uv, ux, uy).r;
    let geometric = n;
#ifdef NORMAL_MAP
    var tn = textureSampleGrad(normal_tex, material_sampler, uv, ux, uy).xyz * 2.0 - vec3<f32>(1.0);
    if (material.alpha.y > 0.5) {
        tn.z = sqrt(max(0.0, 1.0 - dot(tn.xy, tn.xy)));
    }
    let t = normalize(right - n * dot(n, right));
    let b = normalize(top - n * dot(n, top) - t * dot(t, top));
    if ((channels & 2u) != 0u) {
        n = normalize(t * (tn.x * material.params.z) + b * (tn.y * material.params.z) + n * max(tn.z, 0.05));
    }
#endif
    let metallic = select(0.0, clamp(material.params.x * mr.b, 0.0, 1.0), (channels & 4u) != 0u);
    let rough = select(1.0, clamp(material.params.y * mr.g, 0.045, 1.0), (channels & 8u) != 0u);
    let diffuse = base.rgb * (1.0 - metallic);
    let f0 = mix(vec3<f32>(0.04), base.rgb, metallic);
    let screen = screen_shadows(in.clip.xy);
    let own = select(1.0, mix(1.0, occ_tex, material.params.w), (channels & 16u) != 0u);
    let occ = own * screen.x;

    var color = select(vec3<f32>(0.0), material.emissive.rgb * emissive, (channels & 32u) != 0u);
    var intensity = frame.env.x;
    var spec_dir = reflected_direction(-v, n);
    var layer = 0;
    let probe = u32(in.params.z);
    if (probe > 0u) {
        let p = frame.probes[probe - 1u];
        spec_dir = box_project(world, spec_dir, p);
        layer = i32(p.box_min_layer.w);
        intensity = intensity * p.center_intensity.w;
    }
    let sky = textureSampleLevel(env_irradiance, clamp_sampler, n, layer, 0.0).rgb * intensity;
    var ambient = sky * screen.x;
    if (frame.gi_min.w > 0.5) {
        let outside = max(max(frame.gi_min.xyz - world, world - frame.gi_max.xyz), vec3<f32>(0.0));
        let inside = clamp(1.0 - length(outside) * 2.0, 0.0, 1.0);
        if (inside > 0.0) {
            ambient = mix(ambient, gi_irradiance(world, n) * gi_occlusion(screen.x), inside);
        }
    }
    var ambient_light = ambient * own;
    var openness = 1.0;
    if (frame.soft.w > 1.5) {
        let traced = pixel_indirect(in.clip.xy, n);
        ambient_light = mix(ambient_light, traced.rgb * own, traced.a);
        openness = mix(1.0, traced_openness(traced.rgb, sky), traced.a);
    }
    color = color + ambient_light * diffuse;
    let reflected = textureSampleLevel(env_specular, clamp_sampler, spec_dir, layer, rough * frame.env.z).rgb * (intensity * occ * openness);
    let nv = clamp(dot(n, v), 0.0, 1.0);
    let ab = textureSampleLevel(brdf_lut, clamp_sampler, vec2<f32>(nv, rough), 0.0).rg;
    var layers: Layers;
    layers.recovered = recovered_specular(f0, ab);
    color = color + reflected * (f0 * ab.x + ab.y) * (vec3<f32>(1.0) + layers.recovered);

    let view_dist = -(frame.view * at).z;
    let spin = shadow_spin(in.clip.xy);
    let sun_l = -frame.sun_dir.xyz;
    if (dot(n, sun_l) > 0.0) {
        let sun_vis = sun_shadow(world, geometric, view_dist, spin) * screen.y;
        color = color + shade(n, v, sun_l, frame.sun_color.rgb * sun_vis, diffuse, f0, rough, layers.recovered);
    }
    let cl = clusters[cluster_of(in.clip.xy, view_dist)];
    var left=select(1024u,frame.pixel_lights,frame.pixel_lights>0u);
    for (var words = cl.y; words != 0u && left>0u; words = words & (words - 1u)) {
        let word = firstTrailingBit(words);
        for (var bits = light_index[cl.x + word]; bits != 0u && left>0u; bits = bits & (bits - 1u)) {
            left--;
            let k = word * 32u + firstTrailingBit(bits);
            color = color + point_light(k, world, n, v, diffuse, f0, rough, spin, vec4<f32>(0.0), layers);
        }
    }
    return vec4<f32>(color, opacity);
#endif
}
