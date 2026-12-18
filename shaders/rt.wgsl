// Real-time ray tracing (god3.rt_trace, decision 0017): a compute shader
// traces each pixel's rays through a two-level BVH of the scene (a BVH per
// mesh in object space, and one over the frame's instances) and writes
// three words per cell of a half-resolution grid to rt_out:
//
//	0: pack4x8unorm(ambient occlusion, sun visibility, 0, 1)
//	1, 2: the mirror reflection's radiance (rgb) and 1 if it hit, as
//	      pack2x16float pairs; 0 alpha means the sky (use the IBL)
//
// The resolve passes filter the noisy AO and shadow words over 5x5 pixels
// of similar depth, and (god3.rt_resolve_ao, god3.rt_resolve_refl) copy them
// into the AO map and the reflection texture the opaque pass reads.
// Positions and normals come from the depth prepass, like SSAO.
#include "frame.wgsl"
#include "rt_compute.wgsl"
#include "cloud_shadow.wgsl"

const RT_STACK: u32 = 32u;
const BOX_MISS: f32 = 3.0e38;
const RT_FAR: f32 = 1e4;
const AO_REACH: f32 = 1.0;

struct Hit {
    t: f32,
    inst: u32,
    tri: u32,
    hit: bool,
    uv: vec2<f32>, // barycentrics of corners 1 and 2
};

// The distance at which o + t d enters the box, or BOX_MISS.
fn box_t(bmin: vec3<f32>, bmax: vec3<f32>, o: vec3<f32>, inv: vec3<f32>, tmax: f32) -> f32 {
    let a = (bmin - o) * inv;
    let b = (bmax - o) * inv;
    let lo = min(a, b);
    let hi = max(a, b);
    let t0 = max(max(lo.x, lo.y), max(lo.z, 0.0));
    let t1 = min(min(hi.x, hi.y), min(hi.z, tmax));
    return select(BOX_MISS, t0, t0 <= t1);
}

// Möller-Trumbore, both faces: the distance (-1 for a miss) and the
// barycentrics of b and c.
fn tri_hit(o: vec3<f32>, d: vec3<f32>, a: vec3<f32>, b: vec3<f32>, c: vec3<f32>) -> vec3<f32> {
    let e1 = b - a;
    let e2 = c - a;
    let p = cross(d, e2);
    let det = dot(e1, p);
    if (abs(det) < 1e-12) {
        return vec3<f32>(-1.0);
    }
    let inv = 1.0 / det;
    let s = o - a;
    let u = dot(s, p) * inv;
    if (u < 0.0 || u > 1.0) {
        return vec3<f32>(-1.0);
    }
    let q = cross(s, e1);
    let v = dot(d, q) * inv;
    if (v < 0.0 || u + v > 1.0) {
        return vec3<f32>(-1.0);
    }
    return vec3<f32>(dot(e2, q) * inv, u, v);
}

fn tlas_or_blas(blas: bool, i: u32) -> BvhNode {
    if (blas) {
        return blas_nodes[i];
    }
    return tlas_nodes[i];
}

// The nearest hit along o + t d for t in (0, tmax), or with any, the first.
// One stack walks both levels: a leaf of the instances' BVH holds one
// instance, whose BVH is walked in its object space (t is the same there)
// until the stack drops back to where it was entered. Children are tested
// at their parent and the nearer is visited first.
fn trace(o: vec3<f32>, d: vec3<f32>, tmax: f32, any: bool) -> Hit {
    var best = Hit(tmax, 0u, 0u, false, vec2<f32>(0.0));
    let inv_d = 1.0 / d;
    if (arrayLength(&tlas_nodes) == 0u || box_t(tlas_nodes[0].bmin, tlas_nodes[0].bmax, o, inv_d, tmax) == BOX_MISS) {
        return best;
    }
    var stack: array<u32, RT_STACK>;
    var sp = 0u;
    var cur = 0u;
    var blas = false;
    var exit_sp = 0u;
    var base = 0u; // the instance's first node
    var tri_base = 0u;
    var inst_i = 0u;
    var ro = o;
    var rd = d;
    var ri = inv_d;
    loop {
        var next = false;
        let nd = tlas_or_blas(blas, base + cur);
        if (nd.count == 0u) {
            let l = nd.left_or_first;
            let cl = tlas_or_blas(blas, base + l);
            let cr = tlas_or_blas(blas, base + l + 1u);
            let tl = box_t(cl.bmin, cl.bmax, ro, ri, best.t);
            let tr = box_t(cr.bmin, cr.bmax, ro, ri, best.t);
            if (tl != BOX_MISS && tr != BOX_MISS) {
                var far = l;
                cur = l + 1u;
                if (tl <= tr) {
                    cur = l;
                    far = l + 1u;
                }
                if (sp < RT_STACK) {
                    stack[sp] = far;
                    sp = sp + 1u;
                }
                next = true;
            } else if (tl != BOX_MISS) {
                cur = l;
                next = true;
            } else if (tr != BOX_MISS) {
                cur = l + 1u;
                next = true;
            }
        } else if (blas) {
            for (var j = 0u; j < nd.count; j = j + 1u) {
                let tri = (tri_base + nd.left_or_first + j) * 3u;
                let th = tri_hit(ro, rd, blas_tris[tri].xyz, blas_tris[tri + 1u].xyz, blas_tris[tri + 2u].xyz);
                if (th.x > 0.0 && th.x < best.t) {
                    best = Hit(th.x, inst_i, tri / 3u, true, th.yz);
                    if (any) {
                        return best;
                    }
                }
            }
        } else {
            // Into the instance's BVH, in its object space.
            inst_i = nd.left_or_first;
            let inst = rt_instances[inst_i];
            let lo = vec3<f32>(dot(inst.inv0, vec4<f32>(o, 1.0)), dot(inst.inv1, vec4<f32>(o, 1.0)), dot(inst.inv2, vec4<f32>(o, 1.0)));
            let ld = vec3<f32>(dot(inst.inv0.xyz, d), dot(inst.inv1.xyz, d), dot(inst.inv2.xyz, d));
            let li = 1.0 / ld;
            let root = blas_nodes[inst.offsets.x];
            if (box_t(root.bmin, root.bmax, lo, li, best.t) != BOX_MISS) {
                blas = true;
                exit_sp = sp;
                base = inst.offsets.x;
                tri_base = inst.offsets.y;
                ro = lo;
                rd = ld;
                ri = li;
                cur = 0u;
                next = true;
            }
        }
        if (!next) {
            if (blas && sp == exit_sp) {
                blas = false;
                base = 0u;
                ro = o;
                rd = d;
                ri = inv_d;
            }
            if (sp == 0u) {
                break;
            }
            sp = sp - 1u;
            cur = stack[sp];
        }
    }
    return best;
}

// A corner's normal, octahedron-encoded in its w.
fn corner_normal(w: f32) -> vec3<f32> {
    let e = unpack2x16snorm(bitcast<u32>(w));
    var n = vec3<f32>(e.x, e.y, 1.0 - abs(e.x) - abs(e.y));
    if (n.z < 0.0) {
        let s = select(vec2<f32>(-1.0), vec2<f32>(1.0), n.xy >= vec2<f32>(0.0));
        n = vec3<f32>((1.0 - abs(n.yx)) * s, n.z);
    }
    return n;
}

// The world normal at a hit: the corners' normals, interpolated.
fn hit_normal(h: Hit) -> vec3<f32> {
    let k = h.tri * 3u;
    var n = corner_normal(blas_tris[k].w) * (1.0 - h.uv.x - h.uv.y) + corner_normal(blas_tris[k + 1u].w) * h.uv.x +
        corner_normal(blas_tris[k + 2u].w) * h.uv.y;
    if (dot(n, n) < 1e-8) {
        let a = blas_tris[k].xyz;
        n = cross(blas_tris[k + 1u].xyz - a, blas_tris[k + 2u].xyz - a);
    }
    let inst = rt_instances[h.inst];
    // Normals transform by the inverse transpose: the inverse's rows.
    return normalize(inst.inv0.xyz * n.x + inst.inv1.xyz * n.y + inst.inv2.xyz * n.z);
}

fn view_pos(px: vec2<i32>) -> vec3<f32> {
    let size = vec2<i32>(frame.viewport.xy) - vec2<i32>(1);
    let q = clamp(px, vec2<i32>(0), size);
    let d = textureLoad(rt_depth, q, 0);
    let uv = (vec2<f32>(q) + 0.5) * frame.viewport.zw;
    let v = frame.inv_proj * vec4<f32>(uv.x * 2.0 - 1.0, 1.0 - uv.y * 2.0, max(d, 1e-7), 1.0);
    return v.xyz / v.w;
}

fn hash2(p: vec2<u32>, k: u32) -> vec2<f32> {
    var h = p.x * 1664525u + p.y * 1013904223u + k * 2654435769u;
    h = (h ^ (h >> 16u)) * 2246822519u;
    let a = h ^ (h >> 13u);
    let b = (a * 3266489917u) ^ (a >> 16u);
    return vec2<f32>(f32(a & 0xffffu), f32(b & 0xffffu)) / 65536.0;
}

// A direction in the cone of half-angle tan_half around axis.
fn cone_dir(axis: vec3<f32>, tan_half: f32, r: vec2<f32>) -> vec3<f32> {
    let t = normalize(select(cross(axis, vec3<f32>(0.0, 1.0, 0.0)), cross(axis, vec3<f32>(1.0, 0.0, 0.0)), abs(axis.y) > 0.9));
    let b = cross(axis, t);
    let rad = sqrt(r.x) * tan_half;
    let a = r.y * 6.2831853;
    return normalize(axis + (t * cos(a) + b * sin(a)) * rad);
}

// Each invocation traces one cell of a half-resolution grid, for the
// top-left pixel of its 2x2 block; the resolve filters them back up.
@compute @workgroup_size(8, 8)
fn cs_trace(@builtin(global_invocation_id) id: vec3<u32>) {
    let w = u32(frame.viewport.x);
    let h = u32(frame.viewport.y);
    let cw = (w + 1u) / 2u;
    if (id.x >= cw || id.y >= (h + 1u) / 2u) {
        return;
    }
    let i = (id.y * cw + id.x) * 3u;
    let px = vec2<i32>(id.xy * 2u);
    let depth = textureLoad(rt_depth, px, 0);
    if (depth <= 0.0) {
        rt_out[i] = pack4x8unorm(vec4<f32>(1.0));
        rt_out[i + 1u] = 0u;
        rt_out[i + 2u] = 0u;
        return;
    }
    // The view-space position and normal, as SSAO finds them.
    let p = view_pos(px);
    let r = view_pos(px + vec2<i32>(1, 0)) - p;
    let l = p - view_pos(px - vec2<i32>(1, 0));
    let dn = view_pos(px + vec2<i32>(0, 1)) - p;
    let up = p - view_pos(px - vec2<i32>(0, 1));
    var dx = r;
    if (dot(r, r) <= 0.0 || (dot(l, l) > 0.0 && abs(l.z) < abs(r.z))) {
        dx = l;
    }
    var dy = dn;
    if (dot(dn, dn) <= 0.0 || (dot(up, up) > 0.0 && abs(up.z) < abs(dn.z))) {
        dy = up;
    }
    var nv = normalize(cross(dy, dx));
    if (dot(nv, -p) < 0.0) {
        nv = -nv;
    }
    let world4 = frame.inv_view_proj * vec4<f32>((vec2<f32>(px) + 0.5) * frame.viewport.zw * vec2<f32>(2.0, -2.0) + vec2<f32>(-1.0, 1.0),
        depth, 1.0);
    let world = world4.xyz / world4.w;
    let n = normalize((vec4<f32>(nv, 0.0) * frame.view).xyz);
    let dist = length(p);
    let o = world + n * (0.002 * dist + 0.01);

    // The sun: one shadow ray in its cone.
    var sun = 1.0;
    let to_sun = -frame.sun_dir.xyz;
    if (dot(to_sun, to_sun) > 0.0 && dot(n, to_sun) > 0.0) {
        let dir = cone_dir(normalize(to_sun), frame.soft.x * 0.5, hash2(id.xy, 1u));
        if (trace(o, dir, RT_FAR, true).hit) {
            sun = 0.0;
        }
    }
    // Ambient occlusion: a cosine-weighted ray a metre long (the resolve
    // averages neighbours).
    let ao_dir = cone_dir(n, 1e3, hash2(id.xy, 2u)); // a very wide cone: close to cosine-weighted
    let ao_hit = trace(o, ao_dir, AO_REACH, false);
    let ao = select(1.0, ao_hit.t / AO_REACH, ao_hit.hit);
    rt_out[i] = pack4x8unorm(vec4<f32>(ao * ao, sun, 0.0, 1.0));

    // The mirror reflection, for glossy surfaces only: a ray from the eye
    // finds the surface (its roughness and smooth normal), and the
    // reflection is lit by the sun (with its shadow) and the sky.
    var refl = vec4<f32>(0.0);
    let eye = frame.camera_pos.xyz;
    let to_p = world - eye;
    let primary = trace(eye, normalize(to_p), length(to_p) * 1.02 + 0.05, false);
    if (primary.hit && rt_instances[primary.inst].albedo.w < 0.5) {
        let v = normalize(to_p);
        var sn = hit_normal(primary);
        if (dot(sn, v) > 0.0) {
            sn = -sn;
        }
        let rd = reflect(v, sn);
        let ro = eye + v * primary.t + sn * (0.002 * dist + 0.01);
        let hit = trace(ro, rd, RT_FAR, false);
        if (hit.hit) {
            let hp = ro + rd * hit.t;
            var hn = hit_normal(hit);
            if (dot(hn, rd) > 0.0) {
                hn = -hn;
            }
            let albedo = rt_instances[hit.inst].albedo.rgb;
            var lit = 0.0;
            let nl = dot(hn, to_sun);
            if (nl > 0.0 && !trace(hp + hn * 0.01, normalize(to_sun), RT_FAR, true).hit) {
                lit = nl * cloud_visibility(hp);
            }
            // Lit as the opaque pass lights a rough surface: the sun, and the
            // environment's irradiance (no point lights or probes).
            let irr = textureSampleLevel(rt_irradiance, rt_sampler, hn, 0, 0.0).rgb * frame.env.x;
            refl = vec4<f32>(albedo * (frame.sun_color.rgb * lit + irr), 1.0);
        }
    }
    rt_out[i + 1u] = pack2x16float(refl.rg);
    rt_out[i + 2u] = pack2x16float(refl.ba);
}
