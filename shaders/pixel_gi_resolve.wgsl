// Per-pixel indirect diffuse light, last stage (god3.pixel_gi_resolve):
// bring the half-resolution cells to full resolution without crossing
// edges, in two bands below the reflections in their texture
// (pixel_gi_sample.wgsl reads them).
#include "frame.wgsl"
#include "rt_resolve_pass.wgsl"
#include "pixel_gi_data.wgsl"

fn pg_word(i: u32) -> u32 { return rt_result[i]; }

@vertex
fn vs_main(@builtin(vertex_index) i: u32) -> @builtin(position) vec4<f32> {
    // Two triangles from the first band's top to the bottom of the pass.
    let corner = vec2<f32>(f32((0x32u >> i) & 1u), f32((0x2cu >> i) & 1u));
    let top = frame.target_size.y / (2.0 * frame.target_size.y + frame.viewport.y);
    let y = mix(top, 1.0, corner.y);
    return vec4<f32>(corner.x * 2.0 - 1.0, 1.0 - 2.0 * y, 0.0, 1.0);
}

fn pg_position(px: vec2<i32>) -> vec3<f32> {
    let uv = (vec2<f32>(px) + 0.5) * frame.viewport.zw;
    let v = frame.inv_proj * vec4<f32>(uv.x * 2.0 - 1.0, 1.0 - uv.y * 2.0, max(textureLoad(rt_resolve_depth, px, 0), 1e-7), 1.0);
    return v.xyz / v.w;
}

@fragment
fn fs_main(@builtin(position) pos: vec4<f32>) -> @location(0) vec4<f32> {
    let height = i32(frame.target_size.y);
    let band = i32(pos.y) / height;
    let px = vec2<i32>(i32(pos.x), i32(pos.y) - band * height);
    if (px.y >= i32(frame.viewport.y) || textureLoad(rt_resolve_depth, px, 0) <= 0.0) { return vec4<f32>(0.0); }
    let cells = pg_cells();
    let p = pg_position(px);
    let home = px / 2;
    let f = vec2<f32>(px - home * 2) * 0.5;
    var sum = PgLight(vec4<f32>(0.0), vec2<f32>(0.0), 0.0);
    var normal = vec3<f32>(0.0);
    var weight = 0.0;
    // The four cells around the pixel, or a wider search at an edge.
    for (var reach = 0; reach < 3 && weight < 0.05; reach++) {
        for (var y = -reach; y <= reach + 1; y++) {
            for (var x = -reach; x <= reach + 1; x++) {
                let c = home + vec2<i32>(x, y);
                if (any(c < vec2<i32>(0)) || any(c >= cells)) { continue; }
                let s = pg_surface(pg_at(pg_surfaces(false), 2u, c, cells.x));
                if (s.z <= 0.0) { continue; }
                let n = (frame.view * vec4<f32>(s.n, 0.0)).xyz;
                let off = abs(dot(n, p - pg_position(pg_pixel(c))));
                let side = max(vec2<f32>(0.0), 1.0 - abs(vec2<f32>(f32(x), f32(y)) - f) / f32(reach + 1));
                let w = side.x * side.y * max(0.0, 1.0 - off / (0.01 * abs(p.z) + 0.002));
                if (w <= 0.0) { continue; }
                let l = pg_light(pg_at(PG_B, 4u, c, cells.x));
                sum.moment += l.moment * w;
                sum.chroma += l.chroma * w;
                normal += s.n * w;
                weight += w;
            }
        }
    }
    if (weight <= 0.0 || dot(normal, normal) < 0.000001) { return vec4<f32>(0.0); }
    if (band == 1) {
        sum.moment /= weight;
        sum.chroma /= weight;
        return vec4<f32>(pg_color(sum), 1.0);
    }
    // For light A + B.d the moment along the surface is B/4 and the lobe
    // turned to n gains 2/3 B.n. The part along the normal is already in A.
    let n = normalize(normal);
    let along = sum.moment.xyz - n * dot(n, sum.moment.xyz);
    return vec4<f32>(along * (8.0 / 3.0) / max(sum.moment.w, 0.00001), 0.0);
}
