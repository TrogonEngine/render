// Draws billboards in the 3D scene with the surface function of a particle
// shader. Feature key: LIT adds the scene's light (sun and light shadows,
// environment, irradiance volume).
#include "frame.wgsl"
#include "optical_weight.wgsl"
#include "lit_pass.wgsl"
#include "particle_look.wgsl"
#include "particle_scene.wgsl"
#include "pbr.wgsl"
#include "fog.wgsl"
#ifdef TROGON_LIGHT_EXTRAS
#include "air_media.wgsl"
#endif
#include "particle.wgsl"
#include "particle_atlas.wgsl"

// Bit 28 follows the 4-bit probe index in putBillboard.
const GAUSSIAN_SPLAT: u32 = 0x10000000u;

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
    // The mip level of the texture (particle_lod).
    @location(11) @interpolate(flat) lod: f32,
#ifdef PARTICLE_MOTION
    @location(12) prior_clip: vec4<f32>,
#endif
};

// flipbook fills a particle's frames from the look's settings (see
// particle_scene.wgsl) at its age, seconds and seed.
fn flipbook(out: ptr<function, QuadOut>, look: u32, life: vec3<f32>) {
    let grid = particle_looks[look * 2u];
    let more = particle_looks[look * 2u + 1u];
    let flags = u32(more.x);
    var size: vec3<f32>;
    (*out).frames = particle_frames(grid, flags, life, &size);
    (*out).frame_size = vec4<f32>(size, more.y);
    (*out).extra = (flags >> 3u) & 1u;
}

// quad_lod sets the mip level of a textured particle whose half axes are
// ax and ay in view space, around eye. (A function named texture_... does
// not parse in the gpu module's WGSL front end: it reads as a type.)
fn quad_lod(out: ptr<function, QuadOut>, eye: vec4<f32>, ax: vec3<f32>, ay: vec3<f32>) {
    if (((*out).extra & 1u) == 0u) {
        return;
    }
    let w = max((frame.proj * eye).w, 1e-6);
    let scale = vec2<f32>(frame.proj[0][0], frame.proj[1][1]) * frame.viewport.xy * 0.5 / w;
    let pixels = vec2<f32>(length(ax.xy * scale), length(ay.xy * scale));
    (*out).lod = particle_lod(vec2<f32>(textureDimensions(look_texture)), (*out).frame_size.xy, pixels);
}

// Differentiate clip.xy / clip.w at the centre along each one-sigma
// world axis. This also handles orthographic and asymmetric projections.
fn splat_axis(clip: vec4<f32>, axis: vec3<f32>) -> vec2<f32> {
    let h = frame.view_proj * vec4<f32>(axis,0.0);
    return (h.xy-clip.xy*(h.w/clip.w))*(0.5*frame.viewport.xy/clip.w);
}

@vertex
fn vs_main(@builtin(vertex_index) i: u32, @location(0) center: vec3<f32>,
           @location(1) half_size: vec2<f32>, @location(2) color: vec4<f32>,
           @location(3) right: vec3<f32>, @location(4) up: vec3<f32>,
           @location(5) params: vec4<f32>, @location(6) life: vec3<f32>,
           @location(7) spin: f32, @location(8) shading: u32, @location(9) look: u32,
#ifdef PARTICLE_MOTION
           @location(10) old_center: vec3<f32>, @location(11) old_size: vec2<f32>,
           @location(12) old_right: vec3<f32>, @location(13) old_up: vec3<f32>,
           @location(14) old_spin: vec2<f32>,
#endif
           ) -> QuadOut {
    var corner = vec2<f32>(-1.0, -1.0);
    if (i == 1u || i == 4u || i == 5u) { corner.x = 1.0; }
    if (i == 2u || i == 3u || i == 5u) { corner.y = 1.0; }
    var out: QuadOut;
    out.local = corner;
#ifdef PARTICLE_MOTION
    if (old_spin.y>0.0) {
        let local = corner*old_size;
        if (dot(old_right,old_right)>0.0) {
            out.prior_clip = frame.motion_previous*vec4<f32>(old_center+old_right*local.x+old_up*local.y,1.0);
        } else {
            let prior_eye = frame.prior_view*vec4<f32>(old_center,1.0);
            var side = vec3<f32>(cos(old_spin.x),sin(old_spin.x),0.0);
            var along = vec3<f32>(-side.y,side.x,0.0);
            if (dot(old_up,old_up)>0.0) {
                along = (frame.prior_view*vec4<f32>(old_up,0.0)).xyz;
                side = cross(along,-prior_eye.xyz);
                if (dot(side,side)<1e-8) {side=vec3<f32>(1.0,0.0,0.0);}
                side = normalize(side);
            }
            let shift = side*local.x+along*local.y;
            let previous = frame.proj*(prior_eye+vec4<f32>(shift,0.0));
            out.prior_clip = previous-vec4<f32>(frame.temporal_jitter.xy*previous.w,0.0,0.0);
        }
    }
#endif
    out.color = color;
    out.params = params;
    out.shading = shading;
    out.frame_size = vec4<f32>(1.0, 1.0, 0.0, 0.0);
    if (look > 0u) {
        flipbook(&out, look - 1u, life);
    }
    if ((shading & GAUSSIAN_SPLAT) != 0u) {
        let center_clip = frame.view_proj*vec4<f32>(center,1.0);
        out.clip = vec4<f32>(0.0,0.0,-1.0,1.0);
        if center_clip.w <= 0.00001 {return out;}
        let x = splat_axis(center_clip,right*half_size.x);
        let y = splat_axis(center_clip,up*half_size.y);
        let z = splat_axis(center_clip,cross(right,up)*params.x);
        let row_x = vec3<f32>(x.x,y.x,z.x);
        let row_y = vec3<f32>(x.y,y.y,z.y);
        // Add a subpixel low-pass kernel and preserve integrated opacity.
        let xx = dot(row_x,row_x);
        let yy = dot(row_y,row_y);
        let xy = dot(row_x,row_y);
        let area = cross(row_x,row_y);
        let det = dot(area,area);
        let blurred = det + 0.3*(xx+yy) + 0.09;
        out.color.a *= sqrt(det/blurred);
        // Cholesky factor of the screen covariance maps a unit disc to
        // the projected ellipse without singular eigenvector cases.
        let a = sqrt(xx+0.3);
        let span = 3.0*vec2<f32>(a*corner.x,(xy*corner.x+sqrt(blurred)*corner.y)/a);
        out.clip = center_clip+vec4<f32>(span*2.0*frame.viewport.zw*center_clip.w,0.0,0.0);
        out.world = center;
        out.right = right;
        out.up = up;
        return out;
    }
    if (dot(right, right) > 0.0) {
        out.life = vec4<f32>(life, 1.0);
        out.world = center + right * (corner.x * half_size.x) + up * (corner.y * half_size.y);
        out.clip = frame.proj * (frame.view * vec4<f32>(out.world, 1.0));
        out.right = right;
        out.up = up;
        quad_lod(&out, frame.view * vec4<f32>(center, 1.0), (frame.view * vec4<f32>(right * half_size.x, 0.0)).xyz,
            (frame.view * vec4<f32>(up * half_size.y, 0.0)).xyz);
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
    out.life = vec4<f32>(life, f32((shading >> 29u) & 1u));
    out.clip = frame.proj * (eye + vec4<f32>(offset, 0.0));
    let turn = transpose(mat3x3<f32>(frame.view[0].xyz, frame.view[1].xyz, frame.view[2].xyz));
    out.world = center + turn * offset;
    out.right = turn * side;
    out.up = turn * along;
    quad_lod(&out, eye, side * half_size.x, along * half_size.y);
    return out;
}

#ifdef LIT
// scattered is how much of a light from l the surface sends to the viewer.
fn scattered(n: vec3<f32>, l: vec3<f32>, scatter: f32) -> f32 {
    return mix(max(dot(n, l), 0.0), 0.5, scatter);
}

// area_particle_light is the light of the area light k on a particle: a
// point light at its closest point, as bright as the light seen from there,
// shadowed as the lit surfaces are (pbr.wgsl's area_light).
fn area_particle_light(k: u32, world: vec3<f32>, n: vec3<f32>, scatter: f32, spin: vec2<f32>) -> vec3<f32> {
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
    var atten = scattered(n, dir, scatter) * window * window * cos_light * area / (3.14159265 * max(dist2, 0.04));
    let slot = lights[k].color_shadow.w;
    if (atten > 0.0 && slot >= 0.0) {
        atten = atten * slot_shadow(u32(slot) + select(0u, 1u, dot(to, shape.xyz) < 0.0), world, n, length(to), spin);
    }
    return lights[k].color_shadow.rgb * atten;
}

#ifdef TROGON_LIGHT_EXTRAS
// tube_particle_light is the same for the tube light k, whose outline
// narrows to its round end as it turns towards the particle.
fn tube_particle_light(k: u32, world: vec3<f32>, n: vec3<f32>, scatter: f32, spin: vec2<f32>) -> vec3<f32> {
    let at = lights[k].position_range;
    let to = world - at.xyz;
    let tube = lights[k].cone;
    let t = tube_facing(to, tube.xyz, tube.w);
    let f = t.past / (at.w * at.w);
    if (f >= 1.0) {
        return vec3<f32>(0.0);
    }
    let away = inverseSqrt(t.past);
    let side = length(cross(to, tube.xyz)) / (length(tube.xyz) * max(length(to), 1e-4));
    let straight = max(length(tube.xyz) - tube.w, 0.0);
    let area = 4.0 * straight * tube.w * side + 3.14159265 * tube.w * tube.w;
    let window = 1.0 - f * f;
    var atten = scattered(n, -t.end * away, scatter) * window * window * area / (3.14159265 * max(t.past, 0.04));
    let slot = lights[k].color_shadow.w;
    if (atten > 0.0 && slot >= 0.0) {
        atten = atten * slot_shadow(u32(slot) + local_shadow_face(to, vec4<f32>(0.0), 0.0), world, n, length(to), spin);
    }
    return lights[k].color_shadow.rgb * atten;
}
#endif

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
#ifdef TROGON_LIGHT_EXTRAS
    let moon = scattered(n, -frame.moon_dir.xyz, scatter);
    if (moon > 0.0) {
        sum = sum + moon_light(world, n, view_dist, spin) * moon;
    }
#endif
    let cl = clusters[cluster_of(pos, view_dist)];
    var left=select(1024u,frame.pixel_lights,frame.pixel_lights>0u);
    for (var words = cl.y; words != 0u && left>0u; words = words & (words - 1u)) {
        let word = firstTrailingBit(words);
        for (var bits = light_index[cl.x + word]; bits != 0u && left>0u; bits = bits & (bits - 1u)) {
            left--;
            let k = word * 32u + firstTrailingBit(bits);
            let at = lights[k].position_range;
#ifdef TROGON_LIGHT_EXTRAS
            if (!shares_channel(light_unshared(k))) { continue; }
            if (is_tube(lights[k].direction_type.w)) {
                sum = sum + tube_particle_light(k, world, n, scatter, spin);
                continue;
            }
#endif
            if (lights[k].direction_type.w > 1.5) {
                sum = sum + area_particle_light(k, world, n, scatter, spin);
                continue;
            }
            let d = at.xyz - world;
            let dist2 = dot(d, d);
            let f = dist2 / (at.w * at.w);
            if (f >= 1.0) { continue; }
            let dir = d * inverseSqrt(max(dist2, 1e-6));
            // A light may sit inside the smoke: the falloff stops at 20 cm.
            let window = 1.0 - f * f;
            var atten = scattered(n, dir, scatter) * window * window / max(dist2, 0.04) * beam_attenuation(lights[k],dir);
            var slot = lights[k].color_shadow.w;
            let spot = lights[k].direction_type;
            if (spot.w > 0.5) {
                let cone = lights[k].cone.xy;
                let s = clamp((dot(-dir, spot.xyz) - cone.x) * cone.y, 0.0, 1.0);
                atten = atten * s * s;
            }
            if (atten > 0.0 && slot >= 0.0) {
                slot = slot + f32(local_shadow_face(-d, spot, lights[k].cone.x));
                atten = atten * slot_shadow(u32(slot), world, n, sqrt(dist2), spin);
            }
#ifdef TROGON_LIGHT_EXTRAS
            let picture = light_picture(k);
            if (picture > 0u) {
                atten = max(atten, 0.0);
                sum = sum + lights[k].color_shadow.rgb * projected_image(lights[k], picture, dir, picture_pixel(world, sqrt(dist2))) * atten;
                continue;
            }
#endif
            sum = sum + lights[k].color_shadow.rgb * max(atten, 0.0);
        }
    }
    return sum;
}
#endif

@fragment
fn fs_main(in: QuadOut) -> @location(0) vec4<f32> {
    // At the vertices' mip level: without slopes, a fragment shader runs
    // pixel by pixel on devices that emulate quads (the software one).
    var texel = vec4<f32>(1.0);
    if ((in.extra & 1u) != 0u) {
        let st = vec2<f32>(in.local.x * 0.5 + 0.5, 0.5 - in.local.y * 0.5) * in.frame_size.xy;
        texel = textureSampleLevel(look_texture, look_sampler, in.frames.xy + st, in.lod);
        if (in.frame_size.z > 0.0) {
            texel = mix(texel, textureSampleLevel(look_texture, look_sampler, in.frames.zw + st, in.lod), in.frame_size.z);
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
    if ((in.shading & GAUSSIAN_SPLAT) != 0u) {
        let d2=dot(in.local,in.local);
        if d2>1.0 {discard;}
        alpha=min(0.999,in.color.a*exp(-4.5*d2));
        color=in.color.rgb;
    }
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
#ifdef PARTICLE_MOTION
    if (alpha<0.25) {discard;}
    let tag=clamp(sqrt(in.clip.z),0.0001,0.999);
#ifdef WEIGHTED_MOTION
    let coverage=clamp(alpha,0.0,1.0);
    let density=-log(max(1.0-coverage,0.00001));
    if in.prior_clip.w<=0.0 {return vec4<f32>(0.0,0.0,density,0.0);}
#else
    if in.prior_clip.w<=0.0 {return vec4<f32>(0.0,0.0,0.0,-tag);}
#endif
    let prior_ndc = in.prior_clip.xyz/in.prior_clip.w;
    let now = in.clip.xy*frame.viewport.zw*vec2<f32>(2.0,-2.0)+vec2<f32>(-1.0,1.0)-frame.temporal_jitter.xy;
#ifdef WEIGHTED_MOTION
    return vec4<f32>((prior_ndc.xy-now)*coverage,density,coverage);
#else
    return vec4<f32>(prior_ndc.xy-now,prior_ndc.z,tag);
#endif
#else
#ifdef TROGON_LIGHT_EXTRAS
    color = in_air(color, select(select(1.0, alpha, premultiplied), 0.0, additive), in.world);
#endif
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
#ifdef TROGON_LIGHT_EXTRAS
    color = in_volumes(color, select(select(1.0, alpha, premultiplied), 0.0, additive), in.world);
#endif
    if (frame.optical_blend != 0u && !additive) {
        if (premultiplied) { color /= max(alpha, 0.00001); }
        return optical_weight(color, alpha);
    }
    // Adding ignores the output's alpha: bit 31 applies it here.
    return vec4<f32>(color * select(1.0, alpha, additive), alpha);
#endif
}
