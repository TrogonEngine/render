#include "weather_noise.wgsl"
#include "storms.wgsl"

// Shared by the camera and sunlight rays. p.y is height within the
// bank, from 0 to 1. Return density, broad noise and billow for lighting.
fn cloud_field(p: vec3<f32>, billowWeight: f32, detailWeight: f32) -> vec3<f32> {
    let h = p.y;
    var coverage = frame.cloud_layer.w;
    if frame.storms[0].z>0.0 {
        let local = storm_at(p.xz/frame.cloud_flow.z-frame.cloud_flow.xy).x;
        coverage = mix(coverage,1.0,local);
    }
    let threshold = max(0.0,0.86-coverage);
    let solid = 1.10-coverage;
    let top = 1.0-smoothstep(0.50,1.0,h);
    // Reject empty space before evaluating billows or self-shadowing.
    // The base ramp ends at 0.27 + 1.25*billow >= 0.1075.
    let bound = smoothstep(0.0,0.10,h)*top;
    if (bound <= threshold) { return vec3<f32>(0.0); }
    let q = vec3<f32>(p.x,h*1.16,p.z);
    let base = fog_noise3(q);
    var noise = 0.5+0.64*(base-0.5);
    if ((noise+0.5*(billowWeight+detailWeight))*bound <= threshold) { return vec3<f32>(0.0); }
    var billow = 0.0;
    if (billowWeight > 0.0) {
        billow = billowWeight*(fog_noise3(q*3.0)-0.5);
        noise += billow;
    }
    let extent = smoothstep(0.0,0.27+1.25*billow,h)*top;
    if (detailWeight > 0.0 && (noise+0.5*detailWeight)*extent > threshold) {
        noise += detailWeight*(fog_noise3(q*9.0)-0.5);
    }
    let cover = smoothstep(threshold,solid,noise*extent);
    return vec3<f32>(cover,base,billow);
}
