#include "types.wgsl"

// Bind group 1 of the pass that fills the fog grid.
@group(1) @binding(0) var<uniform> patches: FogVolumes;
