#include "types.wgsl"

// Bind group 0 of the environment capture and filtering passes.
@group(0) @binding(0) var<uniform> env: EnvPass;
@group(0) @binding(1) var env_source: texture_cube<f32>;
@group(0) @binding(2) var env_sampler: sampler;
