// Reads the sea's atlas. Includers bind sea, sea_maps and sea_sampler.
#include "sea_data.wgsl"

fn sea_tap(cascade: u32, map: u32, level: u32, uv: vec2<f32>) -> vec4<f32> {
    let corner = vec2<f32>(sea_corner(level)) + vec2<f32>(1.0 + 258.0 * f32(map * SEA_CASCADES + cascade), 1.0);
    // The first sample is at the corner of the tile, not in the middle of a
    // texel. A texel of another level is where its samples are on average.
    let at = (uv + 0.5 / f32(SEA_SIZE)) * f32(SEA_SIZE >> level);
    return textureSampleLevel(sea_maps, sea_sampler, (corner + at) / SEA_ATLAS, 0.0);
}

// Displacement (map 0) or slope, squeeze and foam (map 1) at a place in
// tiles. Past the last level, waves average out.
fn sea_fetch(cascade: u32, map: u32, place: vec2<f32>, lod: f32) -> vec4<f32> {
    if (lod >= 6.0 && map == 0u) { return vec4<f32>(0.0); }
    let uv = fract(place);
    let l = clamp(lod, 0.0, 5.0);
    let base = u32(l);
    var v = sea_tap(cascade, map, base, uv);
    if (l > f32(base)) { v = mix(v, sea_tap(cascade, map, base + 1u, uv), l - f32(base)); }
    let left = clamp(6.0 - lod, 0.0, 1.0);
    return v * vec4<f32>(left, left, left, 1.0);
}

// Where water at rest at p, in metres from the mesh's centre, is in a cascade.
fn sea_place(cascade: u32, p: vec2<f32>) -> vec2<f32> {
    let c = sea.cascade[cascade];
    return vec2<f32>(c.x * p.x + c.y * p.y, c.x * p.y - c.y * p.x) + c.zw;
}

// Metres along a side of a texel of the first level.
fn sea_texel(cascade: u32) -> f32 {
    return 1.0 / (f32(SEA_SIZE) * length(sea.cascade[cascade].xy));
}
