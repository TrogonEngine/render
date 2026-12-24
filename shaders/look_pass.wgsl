#include "types.wgsl"

// Bind group 2 of the tone mapper of views with a camera look (camera_look.go).
@group(2) @binding(0) var<uniform> look: CameraLook;
// The colour tables: two half floats, then one, for each entry.
@group(2) @binding(1) var<storage, read> look_tables: array<vec2<u32>>;
@group(2) @binding(2) var look_glow: texture_2d<f32>;  // lens flare and halation, exposed
@group(2) @binding(3) var look_cells: texture_2d<f32>; // brightness by place and level (local_exposure.wgsl)
@group(2) @binding(4) var look_heat: texture_2d<f32>;  // xy shift, z distance, w weight of hot air
