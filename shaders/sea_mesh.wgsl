// Moves the vertices that the CPU laid out at rest: their place is in the
// tangent, their depth and their level in the texture coordinates (ocean.go).
#include "sea_mesh_compute.wgsl"
#include "sea_sample.wgsl"

fn sea_rest(i: u32) -> vec2<f32> {
    return vec2<f32>(sea_mesh[i * 12u + 9u], sea_mesh[i * 12u + 10u]);
}

@compute @workgroup_size(64)
fn cs_sea_mesh(@builtin(global_invocation_id) id: vec3<u32>) {
    let side = u32(sea.shape.w);
    if (id.x >= side * side) { return; }
    let k = id.x * 12u;
    let p = sea_rest(id.x);
    let column = id.x % side;
    let row = id.x / side;
    let across = sea_rest(select(id.x + 1u, id.x - 1u, column > 0u)).x - p.x;
    let along = sea_rest(select(id.x + side, id.x - side, row > 0u)).y - p.y;
    let gap = max(abs(across), abs(along));
    let depth = sea_mesh[k + 6u] + sea_mesh[k + 7u];
    let share = sea_shoal(depth, sea.shape);
    var d = vec3<f32>(0.0);
    for (var i = 0u; i < SEA_CASCADES; i++) {
        // Leave out the waves that fall between vertices.
        let lod = log2(max(1.0, gap / sea_texel(i)));
        d += sea_fetch(i, 0u, sea_place(i, p), lod).xyz * select(share.y, share.x, i < 2u);
    }
    // Troughs flatten above the bed.
    let limit = max(0.035, depth * 0.77);
    if (d.y < 0.0) { d.y /= sqrt(1.0 + d.y * d.y / (limit * limit)); }
    sea_mesh[k] = p.x + d.x;
    sea_mesh[k + 1u] = sea_mesh[k + 7u] + d.y;
    sea_mesh[k + 2u] = p.y + d.z;
}
