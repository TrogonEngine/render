// Draws an effect's billboards in the 2D scene with the surface function of
// a particle shader. light2d.wgsl comes before this file. Feature keys:
// LINEAR_OUT, and LIT for particles that take light.
#include "particle_atlas.wgsl"

// The look's texture (a white texel without one), as in 3D's
// particle_look.wgsl. The 2D scene has no depth: Soft does not apply.
@group(1) @binding(0) var look_texture: texture_2d<f32>;
@group(1) @binding(1) var look_sampler: sampler;

struct ParticleOut {
    @builtin(position) clip: vec4<f32>,
    @location(0) uv: vec2<f32>,
    @location(1) @interpolate(flat) color: vec4<f32>,
    @location(2) @interpolate(flat) params: vec4<f32>,
    @location(3) @interpolate(flat) life: vec4<f32>,  // age, seconds, seed, card
    @location(4) @interpolate(flat) frame: vec3<f32>, // the right axis in pixels; height
    @location(5) @interpolate(flat) look: vec4<f32>,  // light, scatter, round; 1 to add (premultiplied is 0)
    // The texture's frames, as in particle_3d.wgsl: the top-left of this
    // one and the next, a frame's size and how much of the next shows, the
    // mip level and 1 when the look has a texture.
    @location(6) @interpolate(flat) frames: vec4<f32>,
    @location(7) @interpolate(flat) frame_size: vec3<f32>,
    @location(8) @interpolate(flat) sampled: vec2<f32>,
};

@vertex
fn vs_main(@builtin(vertex_index) i: u32, @location(0) place: vec4<f32>, // centre, right
           @location(1) up: vec2<f32>, @location(2) axis: vec3<f32>,
           @location(3) color: vec4<f32>, @location(4) params: vec4<f32>,
           @location(5) life: vec4<f32>, @location(6) look: vec4<f32>,
           @location(7) atlas: vec4<f32>, // columns, rows, frames, frames per second
           @location(8) more: vec3<f32>) -> ParticleOut { // flags; the half axes in pixels
    var corner = vec2<f32>(-1.0, -1.0);
    if (i == 1u || i == 4u || i == 5u) { corner.x = 1.0; }
    if (i == 2u || i == 3u || i == 5u) { corner.y = 1.0; }
    var out: ParticleOut;
    out.clip = vec4<f32>(place.xy + place.zw * corner.x + up * corner.y, 0.0, 1.0);
    out.uv = corner;
    out.color = color;
    out.params = params;
    out.life = life;
    out.frame = axis;
    out.look = look;
    let flags = u32(more.x);
    var size: vec3<f32>;
    out.frames = particle_frames(atlas, flags, life.xyz, &size);
    out.frame_size = size;
    if ((flags & 8u) != 0u) {
        out.sampled = vec2<f32>(particle_lod(vec2<f32>(textureDimensions(look_texture)), size.xy, more.yz), 1.0);
    }
    return out;
}

@fragment
fn fs_main(in: ParticleOut) -> @location(0) vec4<f32> {
    var texel = vec4<f32>(1.0);
    if (in.sampled.y > 0.0) {
        let st = vec2<f32>(in.uv.x * 0.5 + 0.5, 0.5 - in.uv.y * 0.5) * in.frame_size.xy;
        texel = textureSampleLevel(look_texture, look_sampler, in.frames.xy + st, in.sampled.x);
        if (in.frame_size.z > 0.0) {
            texel = mix(texel, textureSampleLevel(look_texture, look_sampler, in.frames.zw + st, in.sampled.x), in.frame_size.z);
        }
    }
    let s = surface(Particle(in.uv, in.color, in.params, in.life.x, in.life.y, in.life.z, in.life.w, texel, in.sampled.y));
    var color = s.color.rgb;
#ifdef LIT
    var sn = s.normal;
    if (dot(sn, sn) < 1e-6) {
        sn = ball(in.uv, in.look.z);
    }
    let right = in.frame.xy;
    let up = vec2<f32>(right.y, -right.x); // pixels run down
    let n = normalize(vec3<f32>(right * sn.x + up * sn.y, sn.z));
    color = color * mix(vec3<f32>(1.0), l2_lit(vec3<f32>(in.clip.xy, in.frame.z), n, in.look.y, 0.0).rgb, in.look.x);
#endif
    // Adding ignores the output's alpha.
    return vec4<f32>(l2_shown((color + s.glow) * mix(1.0, s.color.a, in.look.w)), s.color.a);
}
