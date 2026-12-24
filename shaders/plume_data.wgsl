// The volumes of a frame (gfx.Volume), in bricks of 8 cells a side. A sparse
// grid stores the points of each brick apart. The grid of a smoke simulation
// is stored whole, and its index only tells which bricks are empty.
struct Plume {
    from_packet: array<vec4<f32>, 3>, // rows: packet space to grid cells
    to_packet: array<vec4<f32>, 3>,   // and back
    bricks: vec4<u32>,   // along each axis; w points along a side of a whole grid, 0 for a sparse one
    place: vec4<u32>,    // in the pool: x the index, y the points; in the light buffer: z the grid, w the emitters
    lattice: vec4<f32>,  // cells along each axis; w metres along the shortest side of a cell
    albedo: vec4<f32>,   // w anisotropy
    emission: vec4<f32>, // of the highest code; w glow at 1500 K
    range: vec4<f32>,    // x extinction and y kelvins of the highest code, z what heat alone hides, w metres along the longest side of a cell
};

struct PlumeLamp {
    position: vec4<f32>,  // w range
    direction: vec4<f32>, // w cosine of the outer cone, below -1 for a point light
    color: vec4<f32>,     // w 1/(cosine of the inner cone - of the outer)
};

struct Plumes {
    count: vec4<u32>,  // x volumes, y lamps, z points along a side of a light grid
    sun: vec4<f32>,    // towards it, w 1 when it shines
    lamps: array<PlumeLamp, 8>,
    items: array<Plume, 16>,
};
