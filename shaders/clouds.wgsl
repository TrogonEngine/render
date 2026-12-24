#include "cloud_field.wgsl"

// Intersect the view ray with a horizontal cloud bank before sampling.
// Termination at opaque depth allows mountains to emerge through a bank.
fn cloud_bank(dir: vec3<f32>, scene: f32, jitter: f32) -> vec4<f32> {
    let empty = vec4<f32>(0.0,0.0,0.0,1.0);
    let layer = frame.cloud_layer;
    if (layer.z <= 0.0 || layer.w <= 0.0) { return empty; }
    let origin = frame.camera_pos.xyz;
    let flow = frame.cloud_flow;
    var start = 0.0;
    var end = min(flow.w,scene);
    if (abs(dir.y) < 0.00001) {
        if (origin.y < layer.x || origin.y > layer.x+layer.y) { return empty; }
    } else {
        let lo = (layer.x-origin.y)/dir.y;
        let hi = (layer.x+layer.y-origin.y)/dir.y;
        start = max(0.0,min(lo,hi));
        end = min(end,max(lo,hi));
    }
    if (end <= start) { return empty; }
    // Short rays ending on nearby geometry need only a fraction of the
    // requested steps. Keep the full optical path length in either case.
    let delta = vec3<f32>(dir.x*flow.z, dir.y/layer.y, dir.z*flow.z);
    let span = length(delta)*(end-start);
    let steps = max(1.0,ceil(frame.cloud_steps.x*min(1.0,span)));
    let stride = (end-start)/steps;
    let step = delta*stride;
    // Filter each detail octave towards its mean as samples grow farther
    // apart in noise space, especially close to the horizon.
    let footprint = span/steps;
    let billowWeight = 0.26*(1.0-smoothstep(0.18,0.84,footprint));
    let detailWeight = 0.10*(1.0-smoothstep(0.06,0.28,footprint));
    let offset = vec3<f32>((origin.x+flow.x)*flow.z, (origin.y-layer.x)/layer.y, (origin.z+flow.y)*flow.z);
    let first = offset + delta*start + step*(0.5+0.045*(jitter-0.5));
    let light = -frame.sun_dir.xyz;
    let forward = pow(clamp(dot(light,dir),0.0,1.0),9.0);
    let sun = frame.sun_color.rgb*vec3<f32>(1.0,0.88,0.73);
#ifdef TROGON_LIGHT_EXTRAS
    let moon_forward = pow(clamp(dot(-frame.moon_dir.xyz,dir),0.0,1.0),9.0);
#endif
    var trans = 1.0;
    var scatter = vec3<f32>(0.0);
    for (var i=0; i<i32(steps); i=i+1) {
        let p = first+f32(i)*step;
        let h = p.y;
        let field = cloud_field(p,billowWeight,detailWeight);
        let cover = field.x;
        if (cover > 0.0) {
            let q = vec3<f32>(p.x,h*1.16,p.z);
            let lit = field.y-fog_noise3(q+light*0.36);
            let shade = clamp(0.24+h*0.72+lit*1.80+field.z*0.90-0.24*cover,0.0,1.0);
            let sky = mix(vec3<f32>(0.105,0.18,0.26),vec3<f32>(0.009,0.016,0.039),frame.horizon.w)*(0.70+0.76*h);
            var color = sky+sun*(shade+forward*0.40*(1.0-cover));
#ifdef TROGON_LIGHT_EXTRAS
            if (any(frame.moon_color.rgb > vec3<f32>(0.0))) {
                let moon = field.y-fog_noise3(q-frame.moon_dir.xyz*0.36);
                let side = clamp(0.24+h*0.72+moon*1.80+field.z*0.90-0.24*cover,0.0,1.0);
                color += frame.moon_color.rgb*(side+moon_forward*0.40*(1.0-cover));
            }
            for (var k=0u; k<u32(frame.flash_info.x); k++) {
                let away = origin+dir*(start+(f32(i)+0.5)*stride)-frame.flashes[2u*k].xyz;
                let x = length(away)/500.0;
                color += frame.flashes[2u*k+1u].rgb*(exp(-0.2*x)/(1.0+x*x)*clamp(0.55+field.z*1.6-0.3*cover,0.0,1.0));
            }
#endif
            let through = exp(-layer.z*cover*stride);
            scatter += trans*(1.0-through)*color;
            trans *= through;
            if (trans < 0.01) { break; }
        }
    }
    return vec4<f32>(scatter,trans);
}
