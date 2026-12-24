// Input is linear Rec.709 at 80 nits/unit, including the composited HUD.
// Convert primaries before applying the absolute ST 2084 transfer.
fn hdr10_pq(c: vec3<f32>) -> vec3<f32> {
    let rgb = vec3<f32>(
        dot(c,vec3<f32>(0.627404,0.329283,0.043313)),
        dot(c,vec3<f32>(0.069097,0.919540,0.011363)),
        dot(c,vec3<f32>(0.016391,0.088013,0.895596)));
    let p = pow(clamp(rgb*0.008,vec3<f32>(0.0),vec3<f32>(1.0)),vec3<f32>(0.1593017578125));
    return pow((0.8359375+18.8515625*p)/(1.0+18.6875*p),vec3<f32>(78.84375));
}
