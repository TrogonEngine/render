#include "profile.wgsl"

fn beam_attenuation(light:Light,dir:vec3<f32>)->f32{
    let spot=light.direction_type;
    let cone=light.cone;
    return beam_gain(u32(cone.z),u32(max(cone.w,0.0)),-dir,spot.xyz,select(-1.0,cone.x,spot.w>0.5));
}
