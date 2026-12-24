// A liquid of particles (liquid.go), shared by its simulation and drawing.
struct LiquidShape {
    a: vec4<f32>,      // centre, or one end of a capsule; w radius
    b: vec4<f32>,      // half size of a box, or the other end; w 0 sphere, 1 box, 2 capsule, plus 4 for a drain
    x: vec4<f32>,      // axes of a box; w friction
    y: vec4<f32>,
    z: vec4<f32>,
    drive: vec4<f32>,   // velocity
    spin: vec4<f32>,   // angular velocity
};

struct Liquid {
    lo: vec4<f32>,     // corner of the domain; w distance kept from walls
    hi: vec4<f32>,     // w 1 if the sides are open
    grid: vec4<u32>,   // cells along each axis; w their product
    count: vec4<u32>,  // slots in use, slots, particles to add, shapes
    kernel: vec4<f32>, // reach, 1/rest density, softness, gradient factor
    step: vec4<f32>,   // seconds, viscosity, cohesion, clock
    gravity: vec4<f32>,// w highest speed
    field: vec4<f32>,  // corner of the distance grid; w 1/cell, 0 for none
    field_size: vec4<u32>, // points along each axis
    froth: vec4<f32>,  // how easily foam forms
    shapes: array<LiquidShape, 16>,
};
