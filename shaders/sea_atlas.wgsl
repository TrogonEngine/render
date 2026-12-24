// Copies every level of the sea's maps into one texture, which filters them:
// a cascade is a column 258 texels wide, the displacements left and the
// slopes right.
#include "sea_data.wgsl"
#include "sea_atlas_pass.wgsl"
#include "fullscreen.wgsl"

@vertex
fn vs_main(@builtin(vertex_index) i: u32) -> @builtin(position) vec4<f32> {
    return fullscreen(i, 0.0);
}

@fragment
fn fs_main(@builtin(position) pos: vec4<f32>) -> @location(0) vec4<f32> {
    let p = vec2<u32>(pos.xy);
    let column = p.x / 258u;
    let local = vec2<u32>(p.x % 258u, p.y);
    var level = 0u;
    if (local.y >= 258u) {
        level = 1u + select(0u, 1u, local.x >= 130u) + select(0u, 1u, local.x >= 196u)
              + select(0u, 1u, local.x >= 230u) + select(0u, 1u, local.x >= 248u);
    }
    let side = SEA_SIZE >> level;
    let at = local - sea_corner(level);
    if (at.y >= side + 2u) { return vec4<f32>(0.0); }
    let texel = (at + side - 1u) % side;
    let raw = sea_source[column * SEA_CHAIN + sea_level_start(level) + texel.y * side + texel.x];
    return vec4<f32>(unpack2x16float(raw.x), unpack2x16float(raw.y));
}
