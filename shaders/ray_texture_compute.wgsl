#include "types.wgsl"

// Sample the actual uploaded mip chain once per shared texture. Color formats
// are decoded by the device. Store sqrt(linear) to retain dark detail.
@group(0) @binding(0) var source_map: texture_2d<f32>;
@group(0) @binding(1) var source_sampler: sampler;
@group(0) @binding(2) var<storage, read_write> tile: array<u32>;
@group(0) @binding(3) var<uniform> tile_material: Material;

@compute @workgroup_size(8,8)
fn cs_tile(@builtin(global_invocation_id) id: vec3<u32>) {
    let size = textureDimensions(source_map, 0);
    var mip = max(log2(f32(max(size.x, size.y)) / 128.0), 0.0);
    var uv = (vec2<f32>(id.xy) + vec2<f32>(0.5)) / 128.0;
    // Slot zero is always resident, includes a one-texel gutter and
    // covers the entire virtual image even as finer pages are evicted.
    let root = tile_material.uv_sets.y;
    if (root != 0u) {
        uv = (vec2<f32>(1.0) + uv * f32(root)) / vec2<f32>(size);
        mip = 0.0;
    }
    let color = textureSampleLevel(source_map, source_sampler, uv, mip);
    tile[id.y * 128u + id.x] = pack4x8unorm(vec4<f32>(sqrt(max(color.rgb, vec3<f32>(0.0))), color.a));
}
