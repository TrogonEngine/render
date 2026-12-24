// The end of the program that draws the heat of particles. What comes before
// is particle_3d.wgsl up to its fragment shader (heatFile in heat.go), with the
// look's Heat in params.x.
#include "heat_air.wgsl"

@fragment
fn fs_main(in: QuadOut) -> @location(0) vec4<f32> {
    let r2 = dot(in.local, in.local);
    if (r2 >= 1.0 || in.params.x <= 0.0) { discard; }
    var cover = in.color.a * (1.0 - r2) * (1.0 - r2);
    if ((in.extra & 1u) != 0u) {
        let st = vec2<f32>(in.local.x * 0.5 + 0.5, 0.5 - in.local.y * 0.5) * in.frame_size.xy;
        cover *= textureSampleLevel(look_texture, look_sampler, in.frames.xy + st, in.lod).a;
    }
    let z = -(frame.view * vec4<f32>(in.world, 1.0)).z;
    let behind = textureLoad(scene_distance, vec2<i32>(in.clip.xy) * 2, 0).r;
    if (behind <= z || cover <= 0.0) { discard; }
    let spot = 4.0 * frame.viewport.w / abs(frame.proj[1][1]);
    // Each particle has air of its own, that rises faster than it does.
    let moved = vec3<f32>(in.life.z * 40.0, in.life.y * 0.7, in.life.z * 13.0);
    let bend = heat_ripple(in.world, moved, 0.15, z * spot);
    let weight = in.params.x * cover;
    return vec4<f32>(heat_shift(bend * (2.0 * HEAT_BEND * weight)), z * weight, weight);
}
