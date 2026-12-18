// The copies of the frame, and the pictures over it. Features: ENCODE and
// DECODE go from linear to sRGB values and back, and IMAGE has an opacity.

@group(0) @binding(0) var<uniform> opacity: vec4<f32>;
@group(0) @binding(1) var src: texture_2d<f32>;
@group(0) @binding(2) var src_sampler: sampler;

struct Out {
    @builtin(position) position: vec4<f32>,
    @location(0) uv: vec2<f32>,
}

@vertex
fn vs_main(@builtin(vertex_index) i: u32) -> Out {
    let at = vec2<f32>(f32((i << 1u) & 2u), f32(i & 2u));
    return Out(vec4<f32>(at.x * 2.0 - 1.0, 1.0 - at.y * 2.0, 0.0, 1.0), at);
}

fn encode(c: vec3<f32>) -> vec3<f32> {
    let hi = 1.055 * pow(max(c, vec3<f32>(1e-6)), vec3<f32>(1.0 / 2.4)) - 0.055;
    return select(hi, c * 12.92, c <= vec3<f32>(0.0031308));
}

fn decode(c: vec3<f32>) -> vec3<f32> {
    return select(pow((c + 0.055) / 1.055, vec3<f32>(2.4)), c / 12.92, c <= vec3<f32>(0.04045));
}

// Pixel by pixel: the targets can be larger than the view.
@fragment
fn fs_copy(in: Out) -> @location(0) vec4<f32> {
    let c = textureLoad(src, vec2<i32>(in.position.xy), 0).rgb;
#ifdef ENCODE
    return vec4<f32>(encode(c), 1.0);
#else
#ifdef DECODE
    return vec4<f32>(decode(c), 1.0);
#else
    return vec4<f32>(c, 1.0);
#endif
#endif
}

// All of src on all of the target, for smaller copies and for pictures.
@fragment
fn fs_fit(in: Out) -> @location(0) vec4<f32> {
    return textureSampleLevel(src, src_sampler, in.uv, 0.0) * opacity.x;
}
