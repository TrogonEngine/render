// How a wind sea looks from a pixel: what its waves are there, and how much
// of them is too small to see and only roughens it.
#include "sea_surface.wgsl"
#include "sea_sample.wgsl"

struct SeaLook {
    slope: vec2<f32>,
    crest: f32,    // how far crests are squeezed together
    foam: f32,     // above 0 where there is foam, in deviations
    blur: f32,     // deviation of the foam that a pixel does not resolve
    variance: f32, // of the slope that a pixel does not resolve, along one axis
};

// rest is where the water was, in metres from the mesh's centre, and gust
// what the wind makes of the short waves here.
fn sea_look(rest: vec2<f32>, depth: f32, gust: f32) -> SeaLook {
    let along = length(dpdx(rest));
    let down = length(dpdy(rest));
    // Level of detail for the shorter side of the pixel's footprint. The
    // four samples below cover the longer one.
    let longest = max(along, down);
    let shortest = clamp(min(along, down), longest / 16.0, longest);
    let axis = select(dpdy(rest), dpdx(rest), along > down);
    let size = max(shortest, longest * 0.25);
    let share = sea_shoal(depth, sea.shape);
    var out: SeaLook;
    var squeeze = 0.0;
    out.foam = -sea.foam[SEA_CASCADES - 1u].x;
    for (var i = 0u; i < SEA_CASCADES; i++) {
        let lod = log2(max(1e-4, size / sea_texel(i)));
        var v = vec4<f32>(0.0);
        if (lod < 6.0) {
            if (longest > 1.5 * size && lod > -1.0) {
                for (var j = 0; j < 4; j++) {
                    v += 0.25 * sea_fetch(i, 1u, sea_place(i, rest + axis * ((f32(j) - 1.5) * 0.25)), lod);
                }
            } else {
                v = sea_fetch(i, 1u, sea_place(i, rest), lod);
            }
        } else if (i < 4u) {
            v.w = sea_fetch(i, 1u, sea_place(i, rest), 5.0).w;
        }
        let amount = select(share.y * select(1.0, gust, i > 2u), share.x, i < 2u);
        let level = clamp(lod, 0.0, 6.0);
        let l = u32(level);
        let next = min(l + 1u, 6u);
        let lost = mix(sea.lost[2u * i + l / 4u][l % 4u], sea.lost[2u * i + next / 4u][next % 4u], level - f32(l));
        out.variance += lost * amount * amount;
        out.slope += v.xy * amount;
        squeeze += v.z * amount;
        out.foam += v.w * sea.foam[i].z * min(1.0, 1.3 * amount);
        out.blur += sea.foam[i].w * lost / max(1e-6, sea.lost[2u * i + 1u].z);
    }
    out.slope /= max(0.4, 1.0 + squeeze);
    out.crest = clamp(-squeeze, 0.0, 1.0);
    out.blur = sqrt(out.blur);
    return out;
}
