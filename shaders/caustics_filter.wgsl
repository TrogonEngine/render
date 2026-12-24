// Accumulates caustics over frames. Their history follows the camera and
// is short while a light or a caster moves.
#include "frame.wgsl"
#include "caustics_compute.wgsl"
#include "caustics_data.wgsl"

fn caustic_word(i: u32) -> u32 { return caustic_data[i]; }

@compute @workgroup_size(8, 8)
fn cs_accumulate(@builtin(global_invocation_id) id: vec3<u32>) {
    let px = vec2<i32>(id.xy);
    let size = caustic_size();
    if (any(px >= size)) { return; }
    let at = caustic_at(px, false);
    let depth = textureLoad(caustic_scene, px, 0);
    if (depth <= 0.0) {
        caustic_data[at] = 0u;
        caustic_data[at + 1u] = 0u;
        caustic_data[at + 2u] = 0u;
        return;
    }
    let ndc = (vec2<f32>(px) + 0.5) / vec2<f32>(size) * vec2<f32>(2.0, -2.0) + vec2<f32>(-1.0, 1.0);
    let far = frame.inv_view_proj * vec4<f32>(ndc, depth, 1.0);
    let world = vec4<f32>(far.xyz / far.w, 1.0);
    let z = -(frame.view * world).z;
    var past = vec3<f32>(0.0);
    var frames = 0.0;
    var weight = 0.0;
    let clip = vec4<f32>(dot(caustic_row(16u), world), dot(caustic_row(20u), world), dot(caustic_row(24u), world), dot(caustic_row(28u), world));
    if (caustic_word(5u) != 0u && clip.w > 0.0) {
        let there = -dot(caustic_row(32u), world);
        let grid = (clip.xy / clip.w * vec2<f32>(0.5, -0.5) + 0.5) * vec2<f32>(caustic_old_size()) - 0.5;
        let f = fract(grid);
        for (var k = 0; k < 4; k++) {
            let bit = vec2<i32>(k & 1, k >> 1u);
            let q = vec2<i32>(floor(grid)) + bit;
            if (any(q < vec2<i32>(0)) || any(q >= caustic_old_size())) { continue; }
            let i = caustic_at(q, true);
            if (abs(caustic_float(i + 2u) - there) > 0.02 * there) { continue; }
            let side = select(vec2<f32>(1.0) - f, f, bit == vec2<i32>(1));
            let w = side.x * side.y;
            let b = unpack2x16float(caustic_word(i + 1u));
            past += w * vec3<f32>(unpack2x16float(caustic_word(i)), b.x);
            frames += w * b.y;
            weight += w;
        }
    }
    if (weight > 0.01) {
        past /= weight;
        frames /= weight;
    }
    frames = min(frames, caustic_float(11u) - 1.0) + 1.0;
    let now = textureLoad(caustic_splats, px, 0).rgb;
    let c = clamp(mix(past, now, 1.0 / frames), vec3<f32>(-60000.0), vec3<f32>(60000.0));
    caustic_data[at] = pack2x16float(c.rg);
    caustic_data[at + 1u] = pack2x16float(vec2<f32>(c.b, frames));
    caustic_data[at + 2u] = bitcast<u32>(z);
}
