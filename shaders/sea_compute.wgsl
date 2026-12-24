// Bind group 0 of the passes that raise the sea.
#include "sea_data.wgsl"
@group(0) @binding(0) var<uniform> sea_params: Sea;
@group(0) @binding(1) var<storage, read> sea_modes: array<vec4<f32>>; // wave amplitude and turns in a period
@group(0) @binding(2) var<storage, read_write> sea_work: array<vec4<f32>>; // two for each cell: eight real fields
@group(0) @binding(3) var<storage, read_write> sea_foam: array<f32>;
@group(0) @binding(4) var<storage, read_write> sea_chain: array<vec2<u32>>; // all levels of both maps, half floats
