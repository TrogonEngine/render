// Tiles of a tile map (trogon.scene2d.tiles): one instance per tile, a
// clip-space rectangle (left, top, right, bottom) and the tile's part of
// the tileset in texture coordinates (left, top, right, bottom). The
// tileset is sampled at its first level with the nearest texel, so tiles
// that touch do not bleed into each other. A texel is linear light, as an
// sRGB texture gives it. Feature key: LINEAR_OUT for outputs that encode
// sRGB themselves.

@group(1) @binding(0) var tile_texture: texture_2d<f32>;
@group(1) @binding(1) var tile_sampler: sampler;

struct TileOut {
    @builtin(position) clip: vec4<f32>,
    @location(0) uv: vec2<f32>,
};

@vertex
fn vs_main(@builtin(vertex_index) i: u32, @location(0) rect: vec4<f32>,
           @location(1) part: vec4<f32>) -> TileOut {
    var p = rect.xy;
    var uv = part.xy;
    if (i == 1u || i == 4u || i == 5u) { p.x = rect.z; uv.x = part.z; }
    if (i == 2u || i == 3u || i == 5u) { p.y = rect.w; uv.y = part.w; }
    var out: TileOut;
    out.clip = vec4<f32>(p, 0.0, 1.0);
    out.uv = uv;
    return out;
}

@fragment
fn fs_main(in: TileOut) -> @location(0) vec4<f32> {
    let c = textureSampleLevel(tile_texture, tile_sampler, in.uv, 0.0);
#ifdef LINEAR_OUT
    return c;
#else
    let hi = 1.055 * pow(max(c.rgb, vec3<f32>(0.0)), vec3<f32>(1.0 / 2.4)) - 0.055;
    return vec4<f32>(select(hi, c.rgb * 12.92, c.rgb <= vec3<f32>(0.0031308)), c.a);
#endif
}
