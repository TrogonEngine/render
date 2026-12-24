// A wind sea made of five square cascades of waves, each on a lattice of its
// own (ocean_sea.go). A cascade has six levels: 256 texels a side, then half
// of the last.
const SEA_SIZE: u32 = 256u;
const SEA_CASCADES: u32 = 5u;
const SEA_LEVELS: u32 = 6u;
const SEA_CELLS: u32 = 65536u;
const SEA_CHAIN: u32 = 87360u; // cells of all levels of a cascade
const SEA_ATLAS: vec2<f32> = vec2<f32>(2580.0, 388.0);

struct Sea {
    clock: vec4<f32>, // x the share of the period gone by, y foam lost since the last step, z foam lost in a step, w chop
    cascade: array<vec4<f32>, 5>, // cosine and sine of its turn over its length, zw the mesh centre in tiles
    // Of all but the finest: y 1/the hardest squeeze that foam remembers, z
    // what that adds to the foam, w its share of the foam's variance. The
    // finest has x, how much is foam. The unit is the foam's deviation.
    foam: array<vec4<f32>, 5>,
    lost: array<vec4<f32>, 10>, // two for each cascade: variance of the slope that a level has lost, along one axis
    shape: vec4<f32>, // x 1/(1.4*height of the waves), y radius of the mesh, z share of the short waves, w vertices along a side
};

// How much of the long and of the short waves water of a depth carries.
fn sea_shoal(depth: f32, shape: vec4<f32>) -> vec2<f32> {
    return vec2<f32>(clamp(0.05 + depth * shape.x, 0.02, 1.0), clamp(0.2 + 0.8 * depth, 0.05, 1.0) * shape.z);
}

fn sea_level_start(level: u32) -> u32 {
    // 65536 + 16384 + ...: the cells before a level.
    return (SEA_CELLS * 4u - (SEA_CELLS * 4u >> (2u * level))) / 3u;
}

// The corner of a level in its cascade's part of the atlas, with a border of
// one texel around each so that filtering wraps.
fn sea_corner(level: u32) -> vec2<u32> {
    switch level {
        case 0u: { return vec2<u32>(0u, 0u); }
        case 1u: { return vec2<u32>(0u, 258u); }
        case 2u: { return vec2<u32>(130u, 258u); }
        case 3u: { return vec2<u32>(196u, 258u); }
        case 4u: { return vec2<u32>(230u, 258u); }
        default: { return vec2<u32>(248u, 258u); }
    }
}
