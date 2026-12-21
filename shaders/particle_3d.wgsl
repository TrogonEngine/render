// Draws billboards in the 3D scene with the surface function of a particle
// shader. Feature key: LIT adds the scene's light (sun and light shadows,
// environment, irradiance volume).
#include "frame.wgsl"
#include "lit_pass.wgsl"
#include "pbr.wgsl"
#include "fog.wgsl"
#include "particle.wgsl"

struct QuadOut {
    @builtin(position) clip: vec4<f32>,
    @location(0) local: vec2<f32>,
    @location(1) color: vec4<f32>,
    @location(2) @interpolate(flat) params: vec4<f32>,
    @location(3) @interpolate(flat) life: vec4<f32>, // age, seconds, seed, card
    @location(4) @interpolate(flat) shading: u32,
    @location(5) world: vec3<f32>,
    @location(6) @interpolate(flat) right: vec3<f32>,
    @location(7) @interpolate(flat) up: vec3<f32>,
};

@vertex
fn vs_main(@builtin(vertex_index) i: u32, @location(0) center: vec3<f32>,
           @location(1) half_size: vec2<f32>, @location(2) color: vec4<f32>,
           @location(3) right: vec3<f32>, @location(4) up: vec3<f32>,
           @location(5) params: vec4<f32>, @location(6) life: vec3<f32>,
           @location(7) spin: f32, @location(8) shading: u32) -> QuadOut {
    var corner = vec2<f32>(-1.0, -1.0);
    if (i == 1u || i == 4u || i == 5u) { corner.x = 1.0; }
    if (i == 2u || i == 3u || i == 5u) { corner.y = 1.0; }
    var out: QuadOut;
    out.local = corner;
    out.color = color;
    out.params = params;
    out.shading = shading;
    if (dot(right, right) > 0.0) {
        out.life = vec4<f32>(life, 1.0);
        out.world = center + right * (corner.x * half_size.x) + up * (corner.y * half_size.y);
        out.clip = frame.proj * (frame.view * vec4<f32>(out.world, 1.0));
        out.right = right;
        out.up = up;
        return out;
    }
    let eye = frame.view * vec4<f32>(center, 1.0);
    var x = vec2<f32>(cos(spin), sin(spin));
    var side = vec3<f32>(x, 0.0);
    var along = vec3<f32>(-x.y, x.x, 0.0);
    if (dot(up, up) > 0.0) {
        along = (frame.view * vec4<f32>(up, 0.0)).xyz;
        side = cross(along, -eye.xyz);
        if (dot(side, side) < 1e-8) { side = vec3<f32>(1.0, 0.0, 0.0); }
        side = normalize(side);
    }
    let offset = side * (corner.x * half_size.x) + along * (corner.y * half_size.y);
    out.life = vec4<f32>(life, 0.0);
    out.clip = frame.proj * (eye + vec4<f32>(offset, 0.0));
    let turn = transpose(mat3x3<f32>(frame.view[0].xyz, frame.view[1].xyz, frame.view[2].xyz));
    out.world = center + turn * offset;
    out.right = turn * side;
    out.up = turn * along;
    return out;
}

#ifdef LIT
// scattered is how much of a light from l the surface sends to the viewer.
fn scattered(n: vec3<f32>, l: vec3<f32>, scatter: f32) -> f32 {
    return mix(max(dot(n, l), 0.0), 0.5, scatter);
}

// particle_light is the light a white particle reflects at world.
fn particle_light(world: vec3<f32>, n: vec3<f32>, scatter: f32, probe: u32, pos: vec2<f32>) -> vec3<f32> {
    var intensity = frame.env.x;
    var layer = 0;
    if (probe > 0u) {
        layer = i32(frame.probes[probe - 1u].box_min_layer.w);
        intensity = intensity * frame.probes[probe - 1u].center_intensity.w;
    }
    var sum = textureSampleLevel(env_irradiance, clamp_sampler, n, layer, 0.0).rgb * intensity;
    if (frame.gi_min.w > 0.5) {
        let out = max(max(frame.gi_min.xyz - world, world - frame.gi_max.xyz), vec3<f32>(0.0));
        let inside = clamp(1.0 - length(out) * 2.0, 0.0, 1.0);
        if (inside > 0.0) {
            sum = mix(sum, gi_irradiance(world, n), inside);
        }
    }
    let view_dist = -(frame.view * vec4<f32>(world, 1.0)).z;
    let spin = shadow_spin(pos);
    let sun = scattered(n, -frame.sun_dir.xyz, scatter);
    if (sun > 0.0) {
        sum = sum + frame.sun_color.rgb * (sun * sun_shadow(world, n, view_dist, spin));
    }
    let cl = clusters[cluster_of(pos, view_dist)];
    for (var words = cl.y; words != 0u; words = words & (words - 1u)) {
        let word = firstTrailingBit(words);
        for (var bits = light_index[cl.x + word]; bits != 0u; bits = bits & (bits - 1u)) {
            let k = word * 32u + firstTrailingBit(bits);
            let at = lights[k].position_range;
            let d = at.xyz - world;
            let dist2 = dot(d, d);
            let f = dist2 / (at.w * at.w);
            if (f >= 1.0) { continue; }
            let dir = d * inverseSqrt(max(dist2, 1e-6));
            // A light may sit inside the smoke: the falloff stops at 20 cm.
            let window = 1.0 - f * f;
            var atten = scattered(n, dir, scatter) * window * window / max(dist2, 0.04);
            var slot = lights[k].color_shadow.w;
            let spot = lights[k].direction_type;
            if (spot.w > 0.5) {
                let cone = lights[k].cone.xy;
                let s = clamp((dot(-dir, spot.xyz) - cone.x) * cone.y, 0.0, 1.0);
                atten = atten * s * s;
            } else if (slot >= 0.0) {
                slot = slot + f32(cube_face(-d));
            }
            if (atten > 0.0 && slot >= 0.0) {
                atten = atten * slot_shadow(u32(slot), world, n, sqrt(dist2), spin);
            }
            sum = sum + lights[k].color_shadow.rgb * max(atten, 0.0);
        }
    }
    return sum;
}
#endif

@fragment
fn fs_main(in: QuadOut) -> @location(0) vec4<f32> {
    let s = surface(Particle(in.local, in.color, in.params, in.life.x, in.life.y, in.life.z, in.life.w));
    var color = s.color.rgb;
#ifdef LIT
    let look = vec4<f32>(f32(in.shading & 255u), f32((in.shading >> 8u) & 255u), f32((in.shading >> 16u) & 255u), 0.0) / 255.0;
    var sn = s.normal;
    if (dot(sn, sn) < 1e-6) {
        sn = ball(in.local, look.z);
    }
    var front = cross(in.right, in.up);
    if (dot(front, frame.camera_pos.xyz - in.world) < 0.0) {
        front = -front;
    }
    let n = normalize(in.right * sn.x + in.up * sn.y + front * sn.z);
    color = color * mix(vec3<f32>(1.0), particle_light(in.world, n, look.y, (in.shading >> 24u) & 15u, in.clip.xy), look.x);
#endif
    color = color + s.glow;
    let additive = (in.shading >> 31u) == 1u;
    if (frame.fog.x > 0.0) {
        // What an additive particle is laid over has its fog already.
        let ray = in.world - frame.camera_pos.xyz;
        let dir = normalize(ray);
        color = mix(color, select(fog_light(dir), vec3<f32>(0.0), additive), fog_cover(dir, length(ray)));
    }
    // Adding ignores the output's alpha: bit 31 applies it here.
    return vec4<f32>(color * select(1.0, s.color.a, additive), s.color.a);
}
