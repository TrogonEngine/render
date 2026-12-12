#include "frame.wgsl"

struct QuadOut {
    @builtin(position) clip: vec4<f32>,
    @location(0) local: vec2<f32>,
    @location(1) color: vec4<f32>,
};

@vertex
fn vs_main(@builtin(vertex_index) i: u32, @location(0) center: vec3<f32>,
           @location(1) half_size: vec2<f32>, @location(2) color: vec4<f32>,
           @location(3) right: vec3<f32>, @location(4) up: vec3<f32>) -> QuadOut {
    var corner = vec2<f32>(-1.0, -1.0);
    if (i == 1u || i == 4u || i == 5u) { corner.x = 1.0; }
    if (i == 2u || i == 3u || i == 5u) { corner.y = 1.0; }
    let eye = frame.view * vec4<f32>(center, 1.0);
    var out: QuadOut;
    out.clip = frame.proj * (eye + vec4<f32>(corner * half_size, 0.0, 0.0));
    out.local = corner;
    if (dot(right, right) > 0.0) {
        let offset = right * (corner.x * half_size.x) + up * (corner.y * half_size.y);
        out.clip = frame.proj * (frame.view * vec4<f32>(center + offset, 1.0));
        out.local = vec2<f32>(0.0, 0.0);
    }
    out.color = color;
    return out;
}

@fragment
fn fs_main(in: QuadOut) -> @location(0) vec4<f32> {
    let radial = max(0.0, 1.0 - dot(in.local, in.local));
    return vec4<f32>(in.color.rgb, in.color.a * radial * radial);
}
