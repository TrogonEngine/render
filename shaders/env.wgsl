// Environment capture and filtering (god3.env): the procedural sky into a
// cube, GGX prefiltering of a captured cube into the specular mip chain,
// and cosine convolution into the irradiance cube (§6 image-based
// lighting). One draw per face and mip; instance_index carries
// face + 6 * mip.
#include "env_pass.wgsl"
#include "fullscreen.wgsl"

struct FaceOut {
    @builtin(position) pos: vec4<f32>,
    @location(0) uv: vec2<f32>,
    @location(1) @interpolate(flat) face_mip: u32,
};

@vertex
fn vs_face(@builtin(vertex_index) i: u32, @builtin(instance_index) inst: u32) -> FaceOut {
    var out: FaceOut;
    out.pos = fullscreen(i, 0.0);
    out.uv = vec2<f32>(out.pos.x * 0.5 + 0.5, 0.5 - out.pos.y * 0.5);
    out.face_mip = inst;
    return out;
}

// The direction of a texel of a cube face (WebGPU/D3D cube conventions;
// uv in 0..1, v down).
fn face_dir(face: u32, uv: vec2<f32>) -> vec3<f32> {
    let s = uv.x * 2.0 - 1.0;
    let t = uv.y * 2.0 - 1.0;
    switch face {
        case 0u: { return normalize(vec3<f32>(1.0, -t, -s)); }
        case 1u: { return normalize(vec3<f32>(-1.0, -t, s)); }
        case 2u: { return normalize(vec3<f32>(s, 1.0, t)); }
        case 3u: { return normalize(vec3<f32>(s, -1.0, -t)); }
        case 4u: { return normalize(vec3<f32>(s, -t, 1.0)); }
        default: { return normalize(vec3<f32>(-s, -t, -1.0)); }
    }
}

fn sky(dir: vec3<f32>) -> vec3<f32> {
    let h = dir.y;
    if (h >= 0.0) {
        return mix(env.sky_horizon.rgb, env.sky_zenith.rgb, sqrt(h));
    }
    return mix(env.sky_horizon.rgb, env.sky_ground.rgb, sqrt(min(-h * 4.0, 1.0)));
}

@fragment
fn fs_sky(in: FaceOut) -> @location(0) vec4<f32> {
    return vec4<f32>(sky(face_dir(in.face_mip % 6u, in.uv)), 1.0);
}

fn hammersley(i: u32, n: u32) -> vec2<f32> {
    var b = (i << 16u) | (i >> 16u);
    b = ((b & 0x55555555u) << 1u) | ((b & 0xAAAAAAAAu) >> 1u);
    b = ((b & 0x33333333u) << 2u) | ((b & 0xCCCCCCCCu) >> 2u);
    b = ((b & 0x0F0F0F0Fu) << 4u) | ((b & 0xF0F0F0F0u) >> 4u);
    b = ((b & 0x00FF00FFu) << 8u) | ((b & 0xFF00FF00u) >> 8u);
    return vec2<f32>(f32(i) / f32(n), f32(b) * 2.3283064e-10);
}

fn basis(n: vec3<f32>) -> mat3x3<f32> {
    var up = vec3<f32>(0.0, 1.0, 0.0);
    if (abs(n.y) > 0.999) {
        up = vec3<f32>(1.0, 0.0, 0.0);
    }
    let t = normalize(cross(up, n));
    return mat3x3<f32>(t, cross(n, t), n);
}

@fragment
fn fs_prefilter(in: FaceOut) -> @location(0) vec4<f32> {
    let n = face_dir(in.face_mip % 6u, in.uv);
    let rough = env.roughness[in.face_mip / 6u].x;
    if (rough <= 0.0) {
        return vec4<f32>(textureSampleLevel(env_source, env_sampler, n, 0.0).rgb, 1.0);
    }
    let a = rough * rough;
    let count = u32(env.params.y);
    let tbn = basis(n);
    var sum = vec3<f32>(0.0);
    var weight = 0.0;
    for (var i = 0u; i < count; i = i + 1u) {
        let xi = hammersley(i, count);
        let phi = 6.2831853 * xi.x;
        let cos_t = sqrt((1.0 - xi.y) / (1.0 + (a * a - 1.0) * xi.y));
        let sin_t = sqrt(1.0 - cos_t * cos_t);
        let h = tbn * vec3<f32>(sin_t * cos(phi), sin_t * sin(phi), cos_t);
        let l = 2.0 * dot(n, h) * h - n;
        let nl = dot(n, l);
        if (nl > 0.0) {
            sum = sum + textureSampleLevel(env_source, env_sampler, l, 0.0).rgb * nl;
            weight = weight + nl;
        }
    }
    return vec4<f32>(sum / max(weight, 1e-4), 1.0);
}

@fragment
fn fs_irradiance(in: FaceOut) -> @location(0) vec4<f32> {
    let n = face_dir(in.face_mip % 6u, in.uv);
    let tbn = basis(n);
    let count = u32(env.params.y);
    var sum = vec3<f32>(0.0);
    for (var i = 0u; i < count; i = i + 1u) {
        let xi = hammersley(i, count);
        let phi = 6.2831853 * xi.x;
        let cos_t = sqrt(1.0 - xi.y);
        let sin_t = sqrt(xi.y);
        let l = tbn * vec3<f32>(sin_t * cos(phi), sin_t * sin(phi), cos_t);
        sum = sum + textureSampleLevel(env_source, env_sampler, l, 0.0).rgb;
    }
    return vec4<f32>(sum / f32(count), 1.0);
}
