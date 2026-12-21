// What every particle shader gets and returns, in 3D and in 2D. A particle
// shader defines
//
//   fn surface(p: Particle) -> Surface
//
// and the renderer adds the vertex shader, the light and the output. Give
// helpers a prefix of your own: the renderer's names are taken.

struct Particle {
    uv: vec2<f32>,     // -1 to 1 over the quad, y up
    color: vec4<f32>,  // linear RGB, may exceed 1; alpha
    params: vec4<f32>, // the look's own settings
    age: f32,          // 0 at birth to 1 at death
    seconds: f32,      // since birth
    seed: f32,         // 0 to 1, the particle's own
    card: f32,         // 1 for a surface with its own axes, else 0
    texel: vec4<f32>,  // the look's texture at uv, in its atlas frame; white without one
    textured: f32,     // 1 when the look has a texture, else 0
};

struct Surface {
    color: vec4<f32>,  // linear RGB that takes light by the look's Light; alpha
    glow: vec3<f32>,   // linear RGB added whatever the light
    normal: vec3<f32>, // x right, y up, z to the viewer; zero: by the look's Round
};

// painted is a surface of one colour with the look's own shape in light.
fn painted(color: vec4<f32>) -> Surface {
    return Surface(color, vec3<f32>(0.0), vec3<f32>(0.0));
}

// soft_disc is the opacity of the built-in particle: 1 at the centre, 0 at
// the quad's inscribed circle.
fn soft_disc(uv: vec2<f32>) -> f32 {
    let radial = max(0.0, 1.0 - dot(uv, uv));
    return radial * radial;
}

// ball is the normal of a card (bend 0) to a ball (bend 1) at uv.
fn ball(uv: vec2<f32>, bend: f32) -> vec3<f32> {
    let r2 = min(dot(uv, uv), 1.0);
    return normalize(mix(vec3<f32>(0.0, 0.0, 1.0), vec3<f32>(uv, sqrt(1.0 - r2) + 0.001), bend));
}

fn hash21(p: vec2<f32>) -> f32 {
    var q = fract(vec3<f32>(p.x, p.y, p.x) * 0.1031);
    q = q + vec3<f32>(dot(q, q.yzx + vec3<f32>(33.33)));
    return fract((q.x + q.y) * q.z);
}

// noise2 is smooth noise from 0 to 1, about one feature per unit.
fn noise2(p: vec2<f32>) -> f32 {
    let i = floor(p);
    let f = p - i;
    let u = f * f * (vec2<f32>(3.0) - 2.0 * f);
    return mix(mix(hash21(i), hash21(i + vec2<f32>(1.0, 0.0)), u.x),
        mix(hash21(i + vec2<f32>(0.0, 1.0)), hash21(i + vec2<f32>(1.0, 1.0)), u.x), u.y);
}

// fbm adds three octaves of noise2, from 0 to 1.
fn fbm(p: vec2<f32>) -> f32 {
    return (noise2(p) * 4.0 + noise2(p * 2.03 + vec2<f32>(17.0, 5.0)) * 2.0 + noise2(p * 4.01 + vec2<f32>(3.0, 29.0))) / 7.0;
}
