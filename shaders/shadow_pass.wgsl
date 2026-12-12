#include "types.wgsl"

// Bind group 1 of the shadow pass: one shadow-map layer.
@group(1) @binding(0) var<uniform> shadow: ShadowPass;
