#include "skin_profile.wgsl"

// Integrate the normalized two-exponential diffusion profile over annuli.
// The polar area term cancels the 1/r of the surface kernel. Integrating
// the centre disc separately keeps narrow channels sharp at a distance.
fn skin_tail(radius: f32, inverse_distance: vec3<f32>) -> vec3<f32> {
    let e = exp((-radius/3.0)*inverse_distance);
    return e * (0.75 + 0.25*e*e);
}

fn skin_diffuse(uv: vec2<f32>, center: vec3<f32>) -> vec3<f32> {
    if frame.grade.w < 0.5 { return center; }
    let pixel = vec2<i32>(uv * frame.viewport.xy);
    let tag = -textureLoad(hdr,pixel,0).a;
    if tag < bitcast<f32>(SKIN_BASE) || tag >= 16.0 { return center; }
    let code = (bitcast<u32>(tag) - SKIN_BASE) >> 13u;
    if code < 4096u { return center; } // emission or specular only
    let profile = code & 4095u;
    let q = vec3<f32>(vec3<u32>(profile,profile>>4u,profile>>8u) & vec3<u32>(15u));
    let metres = select(vec3<f32>(0.0), 0.001*exp2(0.5*(q-8.0)), q>vec3<f32>(0.0));
    let z = lens_distance(lens_clip(uv,lens_depth(uv)));
    let clip_w = abs(frame.proj[3].w-frame.proj[2].w*z);
    let scale = abs(frame.proj[1].y)*frame.viewport.y / max(2.0*clip_w,1e-5);
    let distance_px = metres*scale;
    let extent = max(max(distance_px.x,distance_px.y),distance_px.z);
    if extent < 0.065 { return center; }

    let inv = 1.0 / max(distance_px,vec3<f32>(0.001));
    let body = center * (f32(code >> 12u) / 3.0);
    var tail = skin_tail(0.5,inv);
    var total = 1.0-tail;
    var sum = body*total;
    // Four rotated crosses concentrate samples in the wider inner lobes.
    // Reject other profiles and geometry across a discontinuity, including
    // pixels with mixed alpha following a transparent overlay.
    let end = clamp(6.0*extent,1.5,24.0);
    var start = 0.5;
    var dir = vec2<f32>(1.0,0.0);
    for (var ring=1; ring<=4; ring++) {
        let edge = 0.5 + (end-0.5)*f32(ring*ring)/16.0;
        let rem = skin_tail(edge,inv);
        let weight = (tail-rem)*0.25;
        let radius = 0.5*(start+edge);
        for (var j=0; j<4; j++) {
            let at = pixel + vec2<i32>(round(dir*radius));
            dir = vec2<f32>(-dir.y,dir.x);
            if any(at<vec2<i32>(0)) || any(at>=vec2<i32>(frame.viewport.xy)) { continue; }
            let tap = textureLoad(hdr,at,0);
            if tap.a >= 0.0 { continue; }
            let other = (bitcast<u32>(-tap.a) - SKIN_BASE) >> 13u;
            if (other & 4095u) != profile || other < 4096u || other >= 16384u { continue; }
            let tap_uv = (vec2<f32>(at)+0.5)*frame.viewport.zw;
            let dz = abs(z-lens_distance(lens_clip(tap_uv,lens_depth(tap_uv))))*scale;
            let surface = sqrt(radius*radius + dz*dz);
            let w = weight*skin_tail(surface-radius,inv)*(radius/surface);
            sum += tap.rgb*(f32(other>>12u)/3.0)*w;
            total += w;
        }
        dir = vec2<f32>(0.83147*dir.x-0.55557*dir.y,0.55557*dir.x+0.83147*dir.y);
        tail = rem;
        start = edge;
    }
    // Apply the normalized filter to diffuse energy alone.
    return center - body + sum/max(total,vec3<f32>(1e-6));
}
