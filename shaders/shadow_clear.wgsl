#include "shadow_pass.wgsl"

// Reset a full projection or just one quadrant to reverse-Z far depth.
// An indirect draw with zero instances retains the previous shadow.
@vertex
fn vs_main(@builtin(vertex_index) i: u32) -> @builtin(position) vec4<f32> {
    var corners = array<vec2<f32>, 6>(
        vec2<f32>(0.0, 0.0), vec2<f32>(1.0, 0.0), vec2<f32>(0.0, 1.0),
        vec2<f32>(0.0, 1.0), vec2<f32>(1.0, 0.0), vec2<f32>(1.0, 1.0));
    var uv = corners[i];
    if (shadow.tile.z > 0.0) {
        uv = (shadow.tile.xy + uv * shadow.tile.z) / shadow.tile.w;
    }
    return vec4<f32>(uv.x * 2.0 - 1.0, 1.0 - uv.y * 2.0, 0.0, 1.0);
}
