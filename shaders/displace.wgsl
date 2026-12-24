// Displacement mapping without a tessellation stage. The CPU gives every
// edge of the mesh its own power-of-two number of segments. A triangle is
// filled with a regular grid as fine as its finest edge, and the grid's
// vertices on a coarser edge slide onto that edge's vertices. Triangles
// between two vertices that meet have no area.
//
// Both triangles of an edge compute its vertices from the same words:
// welded corners, one set of UVs for the edge, one mip. So no gap opens,
// even along UV seams and hard edges. One set of UVs per seam is the idea of
// Castano, "Next-Generation Rendering of Subdivision Surfaces", 2008.

struct Displace {
    size: vec4<u32>,    // vertices, triangles, jobs, words per vertex | the word of its UV << 8
    height: vec4<f32>,  // amplitude, midlevel, UV scale, has a normal map
    // Ground tracks (trails.wgsl), the rows of the instance's transform, and
    // a metre upwards in the space of the mesh. trail_look.y is the depth
    // of the soft layer.
    trail_area: vec4<f32>,
    trail_info: vec4<u32>,
    trail_look: vec4<f32>,
    model_x: vec4<f32>,
    model_y: vec4<f32>,
    model_z: vec4<f32>,
    up: vec4<f32>,
}

// One triangle of the mesh. Edge i runs from corner i to corner (i+1)%3,
// but the last from corner 0 to corner 2.
struct DisplacedFace {
    corner: vec3<u32>,  // vertices in base
    flags: u32,         // bit i: edge i starts at its second end
    weld: vec3<u32>,    // points in welds
    pad: u32,
    seam: array<vec4<f32>, 3>, // UVs of both ends of each edge
}

struct DisplacedPoint {
    normal: vec3<f32>,
    pad: f32,
    uv: vec2<f32>,
    pad1: vec2<f32>,
}

struct DisplaceJob {
    vertex: u32,   // its first vertex
    triangle: u32, // its first triangle
    face: u32,
    levels: u32,   // log2 of the segments: edges 0 to 2, grid
    ends: u32,     // spacing at the corners and inside
    sides: u32,    // spacing on the edges
}

@group(0) @binding(0) var<uniform> displace: Displace;
@group(0) @binding(1) var<storage, read> base: array<u32>;
@group(0) @binding(2) var<storage, read> faces: array<DisplacedFace>;
@group(0) @binding(3) var<storage, read> welds: array<DisplacedPoint>;
@group(0) @binding(4) var<storage, read> jobs: array<DisplaceJob>;
@group(0) @binding(5) var<storage, read_write> vertices: array<u32>;
@group(0) @binding(6) var<storage, read_write> indices: array<u32>;
@group(0) @binding(7) var height_tex: texture_2d<f32>;
@group(0) @binding(8) var height_sampler: sampler;
@group(0) @binding(9) var<storage, read> ltc_table: array<vec4<u32>>;

#include "trails.wgsl"

// The buffers are words, not floats: a packed white is a NaN as a float.
fn load3(vertex: u32, at: u32) -> vec3<f32> {
    let k = vertex * (displace.size.w & 0xffu) + at;
    return bitcast<vec3<f32>>(vec3<u32>(base[k], base[k + 1u], base[k + 2u]));
}

fn load_uv(vertex: u32) -> vec2<f32> {
    let k = vertex * (displace.size.w & 0xffu) + (displace.size.w >> 8u);
    return bitcast<vec2<f32>>(vec2<u32>(base[k], base[k + 1u]));
}

fn store3(at: u32, v: vec3<f32>) {
    vertices[at] = bitcast<u32>(v.x);
    vertices[at + 1u] = bitcast<u32>(v.y);
    vertices[at + 2u] = bitcast<u32>(v.z);
}

// spacing_mip is the mip whose texels are as far apart as the vertices. The
// CPU packs the base-2 logarithm of the UV distance into a byte.
fn spacing_mip(bits: u32) -> f32 {
    let uv = f32(bits & 0xffu) / 12.0 - 16.0;
    let size = vec2<f32>(textureDimensions(height_tex));
    return max(uv + log2(max(size.x, size.y)) - 0.5, 0.0);
}

fn height_at(uv: vec2<f32>, mip: f32) -> f32 {
    return textureSampleLevel(height_tex, height_sampler, uv * displace.height.z, mip).r;
}

struct GridPoint {
    position: vec3<f32>, // on the flat surface
    normal: vec3<f32>,   // the direction it moves in
    uv: vec2<f32>,       // where the height is read
    mip: f32,
}

fn corner_point(f: u32, i: u32, ends: u32) -> GridPoint {
    let w = faces[f].weld[i];
    var p: GridPoint;
    p.position = load3(faces[f].corner[i], 0u);
    p.normal = welds[w].normal;
    p.uv = welds[w].uv;
    p.mip = spacing_mip(ends >> (8u * i));
    return p;
}

// edge_point is the point at the share t of edge e, from the end that both
// its triangles take as the first.
fn edge_point(f: u32, e: u32, t: f32, sides: u32) -> GridPoint {
    var a = select(e, 0u, e == 2u);
    var b = select(e + 1u, 2u, e == 2u);
    var s = t;
    if ((faces[f].flags >> e & 1u) != 0u) {
        let c = a;
        a = b;
        b = c;
        s = 1.0 - t;
    }
    let seam = faces[f].seam[e];
    var p: GridPoint;
    p.position = mix(load3(faces[f].corner[a], 0u), load3(faces[f].corner[b], 0u), s);
    p.normal = normalize(mix(welds[faces[f].weld[a]].normal, welds[faces[f].weld[b]].normal, s));
    p.uv = mix(seam.xy, seam.zw, s);
    p.mip = spacing_mip(sides >> (8u * e));
    return p;
}

fn snap(x: u32, grid: u32, level: u32) -> u32 {
    let s = grid - level;
    return ((x + ((1u << s) >> 1u)) >> s) << s;
}

@compute @workgroup_size(64)
fn cs_vertices(@builtin(global_invocation_id) id: vec3<u32>) {
    if (id.x >= displace.size.x) { return; }
    var lo = 0u;
    var hi = displace.size.z;
    while (hi - lo > 1u) {
        let mid = (lo + hi) / 2u;
        if (jobs[mid].vertex <= id.x) { lo = mid; } else { hi = mid; }
    }
    let job = jobs[lo];
    let f = job.face;
    let grid = job.levels >> 24u & 0xffu;
    let n = 1u << grid;
    // Row r has r+1 vertices. Corner 0 is row 0, the others end row n.
    let k = id.x - job.vertex;
    var r = u32((sqrt(8.0 * f32(k) + 1.0) - 1.0) * 0.5);
    if (r * (r + 1u) / 2u > k) { r -= 1u; }
    if ((r + 1u) * (r + 2u) / 2u <= k) { r += 1u; }
    var c = k - r * (r + 1u) / 2u;

    var p: GridPoint;
    var edge = 3u;
    var step = 0u;
    if (r == n) {
        edge = 1u;
        c = snap(c, grid, job.levels >> 8u & 0xffu);
        step = c;
    } else if (c == 0u) {
        edge = 0u;
        r = snap(r, grid, job.levels & 0xffu);
        step = r;
    } else if (c == r) {
        edge = 2u;
        r = snap(r, grid, job.levels >> 16u & 0xffu);
        c = r;
        step = r;
    }
    let w = vec3<f32>(f32(n - r), f32(r - c), f32(c)) / f32(n);
    if (r == 0u) {
        p = corner_point(f, 0u, job.ends);
    } else if (r == n && c == 0u) {
        p = corner_point(f, 1u, job.ends);
    } else if (r == n && c == n) {
        p = corner_point(f, 2u, job.ends);
    } else if (edge < 3u) {
        p = edge_point(f, edge, f32(step) / f32(n), job.sides);
    }
    let v = faces[f].corner;
    let uv = load_uv(v.x) * w.x + load_uv(v.y) * w.y + load_uv(v.z) * w.z;
    if (edge == 3u) {
        p.position = load3(v.x, 0u) * w.x + load3(v.y, 0u) * w.y + load3(v.z, 0u) * w.z;
        let q = faces[f].weld;
        p.normal = normalize(welds[q.x].normal * w.x + welds[q.y].normal * w.y + welds[q.z].normal * w.z);
        p.uv = uv;
        p.mip = spacing_mip(job.ends >> 24u);
    }
    let h = height_at(p.uv, p.mip);
    var position = p.position + p.normal * ((h - displace.height.y) * displace.height.x);
    if (displace.trail_info.w != 0u) {
        // Corners and edges that meet have the same place, so they find the
        // same track. Its slope is left to the pixels.
        let at = vec4<f32>(position, 1.0);
        let world = vec3<f32>(dot(displace.model_x, at), dot(displace.model_y, at), dot(displace.model_z, at));
        let track = trail_at(TrailMap(displace.trail_area, displace.trail_info, displace.trail_look), world, displace.trail_look.y);
        position += displace.up.xyz * track.height;
    }

    var normal = normalize(load3(v.x, 3u) * w.x + load3(v.y, 3u) * w.y + load3(v.z, 3u) * w.z);
    if (displace.height.w == 0.0) {
        // Without a normal map the light needs the slope of the relief. A
        // small step in UV moves over the surface by the triangle's own
        // derivatives of position (Mikkelsen, "Bump Mapping Unparametrized
        // Surfaces on the GPU", 2010).
        let e1 = load3(v.y, 0u) - load3(v.x, 0u);
        let e2 = load3(v.z, 0u) - load3(v.x, 0u);
        let d1 = load_uv(v.y) - load_uv(v.x);
        let d2 = load_uv(v.z) - load_uv(v.x);
        let det = d1.x * d2.y - d1.y * d2.x;
        let up = cross(e1, e2);
        let area = dot(up, up);
        if (abs(det) > 1e-12 && area > 1e-20) {
            let size = vec2<f32>(textureDimensions(height_tex));
            let e = exp2(p.mip) / (size * displace.height.z);
            let dh = vec2<f32>(
                height_at(uv + vec2<f32>(e.x, 0.0), p.mip) - height_at(uv - vec2<f32>(e.x, 0.0), p.mip),
                height_at(uv + vec2<f32>(0.0, e.y), p.mip) - height_at(uv - vec2<f32>(0.0, e.y), p.mip)) * displace.height.x / (2.0 * e);
            // The height's change along both edges, then its gradient.
            let h1 = dot(dh, d1);
            let h2 = dot(dh, d2);
            let slope = (cross(e2, up) * h1 + cross(up, e1) * h2) / area;
            normal = normalize(normal - slope);
        }
    }

    let words = displace.size.w & 0xffu;
    let at = id.x * words;
    let a = v.x * words;
    let b = v.y * words;
    let d = v.z * words;
    for (var i = 6u; i < min(words, 14u); i++) {
        vertices[at + i] = bitcast<u32>(dot(bitcast<vec3<f32>>(vec3<u32>(base[a + i], base[b + i], base[d + i])), w));
    }
    vertices[at + 11u] = base[a + 11u]; // handedness
    for (var i = 14u; i < words; i++) {
        let color = unpack2x16unorm(base[a + i]) * w.x + unpack2x16unorm(base[b + i]) * w.y + unpack2x16unorm(base[d + i]) * w.z;
        vertices[at + i] = pack2x16unorm(color);
    }
    store3(at, position);
    store3(at + 3u, normal);
}

@compute @workgroup_size(64)
fn cs_indices(@builtin(global_invocation_id) id: vec3<u32>) {
    if (id.x >= displace.size.y) { return; }
    var lo = 0u;
    var hi = displace.size.z;
    while (hi - lo > 1u) {
        let mid = (lo + hi) / 2u;
        if (jobs[mid].triangle <= id.x) { lo = mid; } else { hi = mid; }
    }
    // Row r of the grid holds 2r+1 triangles, one pointing up, one down.
    let k = id.x - jobs[lo].triangle;
    var r = u32(sqrt(f32(k)));
    if (r * r > k) { r -= 1u; }
    if ((r + 1u) * (r + 1u) <= k) { r += 1u; }
    let c = (k - r * r) / 2u;
    let above = jobs[lo].vertex + r * (r + 1u) / 2u + c;
    let below = above + r + 1u;
    let at = id.x * 3u;
    indices[at] = above;
    if ((k - r * r) % 2u == 0u) {
        indices[at + 1u] = below;
        indices[at + 2u] = below + 1u;
    } else {
        indices[at + 1u] = below + 1u;
        indices[at + 2u] = above + 1u;
    }
}
