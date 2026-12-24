// Anchor points on the celestial sphere. A sparse 3D lattice avoids a
// longitude seam and the pinching at the pole of a lat-long star map.
fn starlight(dir: vec3<f32>) -> vec3<f32> {
    let c = cos(frame.zenith.w);
    let s = sin(frame.zenith.w);
    let p = vec3<f32>(dir.x, c*dir.y-s*dir.z, s*dir.y+c*dir.z)*96.0;
    let cell = floor(p);
    let seed = fract(cell * vec3<f32>(0.1031,0.1030,0.0973));
    let h = seed + dot(seed,seed.yzx+33.33);
    let r = fract((h.xxy+h.yxx)*h.zyx);
    let center = 0.17 + 0.66*r;
    let delta = fract(p)-center;
    let brightness = smoothstep(0.74,1.0,fract(dot(r,vec3<f32>(23.7,48.2,87.9))));
    let intensity = brightness * exp(-dot(delta,delta)*158.0);
    return mix(vec3<f32>(0.62,0.78,1.0),vec3<f32>(1.0,0.84,0.67),r.x)*intensity;
}
