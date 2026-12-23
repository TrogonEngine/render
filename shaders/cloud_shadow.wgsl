#include "cloud_field.wgsl"

// Project a receiver towards the sun through the remaining bank. Sample
// only the broad field at three midpoints, independent of camera distance,
// view step budget and shadow cascades. Fade at grazing angles where the
// projected footprint grows without bound.
fn cloud_visibility(world: vec3<f32>) -> f32 {
    let strength = frame.cloud_steps.w;
    let light = -frame.sun_dir.xyz;
    let layer = frame.cloud_layer;
    if (strength <= 0.0 || light.y <= 0.0 || world.y >= layer.x+layer.y) {
        return 1.0;
    }
    let flow = frame.cloud_flow;
    let bottom = max(layer.x,world.y);
    let samples = select(3,9,frame.storms[0].z>0.0);
    let stride = (layer.x+layer.y-bottom)/f32(samples);
    let slope = light.xz/max(0.04,light.y);
    let start = (world.xz+flow.xy+(bottom-world.y)*slope)*flow.z;
    let h = (bottom-layer.x)/layer.y;
    let step = vec3<f32>(slope.x*flow.z,1.0/layer.y,slope.y*flow.z)*stride;
    let first = vec3<f32>(start.x,h,start.y)+0.5*step;
    var density = 0.0;
    for (var i=0; i<samples; i=i+1) {
        density += cloud_field(first+f32(i)*step,select(0.0,0.20,samples>3),0.0).x;
    }
    let through = exp(-layer.z*density*stride/max(0.04,light.y));
    return mix(1.0,through,strength*smoothstep(0.0,0.10,light.y));
}
