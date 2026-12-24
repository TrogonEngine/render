#include "lit_vertex.wgsl"

// RG encodes the physical slot. B encodes the resident mip. Filtering the
// table would interpolate unrelated slots. Only the atlas is filtered.
fn virtual_coords(coords: vec2<f32>) -> vec2<f32> {
    let count = vec2<f32>(textureDimensions(metal_rough_tex));
#ifdef VIRTUAL_REPEAT
    let grid = fract(coords) * count;
#else
    let grid = clamp(coords, vec2<f32>(0.0), vec2<f32>(1.0)) * count;
#endif
    let cell = min(grid, count - vec2<f32>(1.0));
    let page = round(textureLoad(metal_rough_tex, vec2<i32>(cell), 0) * 255.0);
    let local = grid / exp2(page.z) - floor(cell / exp2(page.z));
    let tile = material.alpha.x;
    let pixel = page.xy * (tile + 2.0) + vec2<f32>(1.0) + local * tile;
    return pixel / vec2<f32>(textureDimensions(base_color_tex));
}
fn virtual_base_color(coords: vec2<f32>) -> vec4<f32> {
    let uv = virtual_coords(coords);
    return textureSampleLevel(base_color_tex, material_sampler, uv, 0.0);
}

#ifdef VIRTUAL_BASE_COLOR
#include "lit.wgsl"
#else
@fragment
fn fs_main(in: LitOut) -> @location(0) vec4<f32> {
    let color = virtual_base_color(in.uv);
    if cell_hidden(in.clip.xy, in.fade) { discard; }
    return vec4<f32>(color.rgb * in.color.rgb, 1.0);
}
#endif
