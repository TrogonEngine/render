// Bind group 0 of the liquid simulation.
#include "liquid_data.wgsl"
@group(0) @binding(0) var<uniform> liquid: Liquid;
@group(0) @binding(1) var<storage, read_write> place: array<vec4<f32>>;  // w foam and company (liquid_share), negative for an unused slot
@group(0) @binding(2) var<storage, read_write> speed: array<vec4<f32>>;
@group(0) @binding(3) var<storage, read_write> old_place: array<vec4<f32>>; // in the order of cells
@group(0) @binding(4) var<storage, read_write> old_speed: array<vec4<f32>>;
@group(0) @binding(5) var<storage, read_write> guess: array<vec4<f32>>;  // w the pressure of the constraint
@group(0) @binding(6) var<storage, read_write> cells: array<atomic<u32>>; // live particles, then starts, fills and block sums
@group(0) @binding(7) var<storage, read> added: array<vec4<f32>>;
@group(0) @binding(8) var<storage, read> field: array<f32>;
