// The depth pyramid (god3.hzb, decision 0018): each texel of a level is
// the least depth (reverse Z: the farthest) of the up to 2x2 texels below
// it, level 0 from the view's depth. A level's size is half the last's,
// rounded up, so every texel below is covered exactly once.
#include "frame.wgsl"
#include "hzb_compute.wgsl"

fn below(p: vec2<u32>) -> f32 {
    let s = hzb_step.src;
    if (s.w == 1u) {
        return textureLoad(hzb_depth, vec2<i32>(p), 0);
    }
    return hzb_levels[s.x + p.y * s.y + p.x];
}

@compute @workgroup_size(8, 8)
fn cs_hzb(@builtin(global_invocation_id) id: vec3<u32>) {
    let d = hzb_step.dst;
    if (id.x >= d.y || id.y >= d.z) {
        return;
    }
    let s = hzb_step.src;
    let p = id.xy * 2u;
    var z = below(p);
    if (p.x + 1u < s.y) {
        z = min(z, below(p + vec2<u32>(1u, 0u)));
    }
    if (p.y + 1u < s.z) {
        z = min(z, below(p + vec2<u32>(0u, 1u)));
        if (p.x + 1u < s.y) {
            z = min(z, below(p + vec2<u32>(1u, 1u)));
        }
    }
    hzb_levels[d.x + id.y * d.y + id.x] = z;
}
