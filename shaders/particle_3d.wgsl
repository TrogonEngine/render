// Draws billboards in the 3D scene with the surface function of a particle
// shader. Feature key: LIT adds the scene's light (sun and light shadows,
// environment, irradiance volume).
#include "frame.wgsl"
#include "lit_pass.wgsl"
#include "particle_look.wgsl"
#include "particle_scene.wgsl"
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
    // The texture's frames: the top-left of this one and the next in xy and
    // zw, then the size of a frame, how much of the next shows and the soft
    // distance. Bit 0 of extra: the look has a texture.
    @location(8) @interpolate(flat) frames: vec4<f32>,
    @location(9) @interpolate(flat) frame_size: vec4<f32>,
    @location(10) @interpolate(flat) extra: u32,
};

// flipbook fills a particle's frames from the look's settings (see
// particle_scene.wgsl) at its age, seconds and seed.
fn flipbook(out: ptr<function, QuadOut>, look: u32, life: vec3<f32>) {
    let grid = particle_looks[look * 2u];
    let more = particle_looks[look * 2u + 1u];
    let flags = u32(more.x);
    let cols = max(grid.x, 1.0);
    let count = max(grid.z, 1.0);
    var t = life.x * count;
    if (grid.w > 0.0) {
        t = life.y * grid.w;
    }
    if ((flags & 4u) != 0u) {
        t = t + floor(life.z * count);
    }
    let loops = (flags & 1u) != 0u || (grid.w <= 0.0 && (flags & 4u) != 0u);
    if (loops) {
        t = t - floor(t / count) * count;
    } else {
        t = clamp(t, 0.0, count - 1.0);
    }
    let first = floor(t);
    var next = first + 1.0;
    if (next >= count) {
        next = select(first, 0.0, loops);
    }
    let size = vec2<f32>(1.0 / cols, 1.0 / max(grid.y, 1.0));
    let a = vec2<f32>(first - floor(first / cols) * cols, floor(first / cols));
    let b = vec2<f32>(next - floor(next / cols) * cols, floor(next / cols));
    (*out).frames = vec4<f32>(a * size, b * size);
    (*out).frame_size = vec4<f32>(size, select(0.0, t - first, (flags & 2u) != 0u), more.y);
    (*out).extra = (flags >> 3u) & 1u;
}

@vertex
fn vs_main(@builtin(vertex_index) i: u32, @location(0) center: vec3<f32>,
           @location(1) half_size: vec2<f32>, @location(2) color: vec4<f32>,
           @location(3) right: vec3<f32>, @location(4) up: vec3<f32>,
           @location(5) params: vec4<f32>, @location(6) life: vec3<f32>,
           @location(7) spin: f32, @location(8) shading: u32, @location(9) look: u32) -> QuadOut {
    var corner = vec2<f32>(-1.0, -1.0);
    if (i == 1u || i == 4u || i == 5u) { corner.x = 1.0; }
    if (i == 2u || i == 3u || i == 5u) { corner.y = 1.0; }
    var out: QuadOut;
    out.local = corner;
    out.color = color;
    out.params = params;
    out.shading = shading;
    out.frame_size = vec4<f32>(1.0, 1.0, 0.0, 0.0);
    if (look > 0u) {
        flipbook(&out, look - 1u, life);
    }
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

// area_particle_light is the light of the area light k on a particle: a
// point light at its closest point, as bright as the light seen from there.
fn area_particle_light(k: u32, world: vec3<f32>, n: vec3<f32>, scatter: f32) -> vec3<f32> {
    let at = lights[k].position_range;
    let shape = lights[k].direction_type;
    let kind = u32(shape.w + 0.5);
    let to = world - at.xyz;
    var facing = dot(to, shape.xyz);
    if ((kind & 1u) == 1u) {
        facing = abs(facing);
    }
    if (facing <= 0.0) {
        return vec3<f32>(0.0);
    }
    let half_side = lights[k].cone;
    let right = half_side.xyz;
    let w = length(right);
    let up = cross(shape.xyz, right) * (half_side.w / w);
    var local = vec2<f32>(dot(to, right), dot(to, up)) / vec2<f32>(w * w, half_side.w * half_side.w);
    var area = 4.0 * w * half_side.w;
    if (kind >= 4u) {
        local = local / max(length(local), 1.0);
        area = 3.14159265 * w * w;
    } else {
        local = clamp(local, vec2<f32>(-1.0), vec2<f32>(1.0));
    }
    let d = right * local.x + up * local.y - to;
    let dist2 = dot(d, d);
    let f = dist2 / (at.w * at.w);
    if (f >= 1.0) {
        return vec3<f32>(0.0);
    }
    let dir = d * inverseSqrt(max(dist2, 1e-6));
    let window = 1.0 - f * f;
    // The light's colour is pi * intensity / area: back to its intensity,
    // times the cosine of its face towards the particle.
    let cos_light = facing * inverseSqrt(max(dot(to, to), 1e-6));
    let atten = scattered(n, dir, scatter) * window * window * cos_light * area / (3.14159265 * max(dist2, 0.04));
    return lights[k].color_shadow.rgb * atten;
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
            if (lights[k].direction_type.w > 1.5) {
                sum = sum + area_particle_light(k, world, n, scatter);
                continue;
            }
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
    // The texture's coordinates in a frame, and their slopes, taken here
    // where every pixel of the quad runs the same code.
    let st = vec2<f32>(in.local.x * 0.5 + 0.5, 0.5 - in.local.y * 0.5) * in.frame_size.xy;
    let sx = dpdx(st);
    let sy = dpdy(st);
    var texel = vec4<f32>(1.0);
    if ((in.extra & 1u) != 0u) {
        texel = textureSampleGrad(look_texture, look_sampler, in.frames.xy + st, sx, sy);
        if (in.frame_size.z > 0.0) {
            texel = mix(texel, textureSampleGrad(look_texture, look_sampler, in.frames.zw + st, sx, sy), in.frame_size.z);
        }
    }
    let s = surface(Particle(in.local, in.color, in.params, in.life.x, in.life.y, in.life.z, in.life.w, texel, f32(in.extra & 1u)));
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
    let premultiplied = ((in.shading >> 30u) & 1u) == 1u;
    var alpha = s.color.a;
    if (in.frame_size.w > 0.0) {
        // Soft: fade out over the soft distance in front of the scene.
        let scene = textureLoad(scene_distance, vec2<i32>(in.clip.xy), 0).r;
        let dist = -(frame.view * vec4<f32>(in.world, 1.0)).z;
        let fade = clamp((scene - dist) / in.frame_size.w, 0.0, 1.0);
        alpha = alpha * fade;
        if (premultiplied) {
            color = color * fade;
        }
    }
    if (frame.fog.x > 0.0) {
        // What an additive particle is laid over has its fog already.
        let ray = in.world - frame.camera_pos.xyz;
        let dir = normalize(ray);
        var through = select(fog_light(dir), vec3<f32>(0.0), additive);
        if (premultiplied) {
            through = through * alpha;
        }
        color = mix(color, through, fog_cover(dir, length(ray)));
    }
    // Adding ignores the output's alpha: bit 31 applies it here.
    return vec4<f32>(color * select(1.0, alpha, additive), alpha);
}
