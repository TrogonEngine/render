// Draws an effect's billboards in the 2D scene with the surface function of
// a particle shader. light2d.wgsl comes before this file. Feature keys:
// LINEAR_OUT, and LIT for particles that take light.

struct ParticleOut {
    @builtin(position) clip: vec4<f32>,
    @location(0) uv: vec2<f32>,
    @location(1) @interpolate(flat) color: vec4<f32>,
    @location(2) @interpolate(flat) params: vec4<f32>,
    @location(3) @interpolate(flat) life: vec4<f32>,  // age, seconds, seed, card
    @location(4) @interpolate(flat) frame: vec3<f32>, // the right axis in pixels; height
    @location(5) @interpolate(flat) look: vec4<f32>,  // light, scatter, round; 1 to add (premultiplied is 0)
};

@vertex
fn vs_main(@builtin(vertex_index) i: u32, @location(0) place: vec4<f32>, // centre, right
           @location(1) up: vec2<f32>, @location(2) axis: vec3<f32>,
           @location(3) color: vec4<f32>, @location(4) params: vec4<f32>,
           @location(5) life: vec4<f32>, @location(6) look: vec4<f32>) -> ParticleOut {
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
    return out;
}

@fragment
fn fs_main(in: ParticleOut) -> @location(0) vec4<f32> {
    let s = surface(Particle(in.uv, in.color, in.params, in.life.x, in.life.y, in.life.z, in.life.w, vec4<f32>(1.0), 0.0));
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
