// Wrap both horizontal lattice axes at the same period as Atmosphere.Apply.
fn fog_noise3(p: vec3<f32>) -> f32 {
    let i = floor(p);
    let u = fract(p);
    let f = u * u * (3.0 - 2.0 * u);
    let iz = i.z - 1024.0 * floor(i.z / 1024.0);
    let iz1 = iz + 1.0 - 1024.0 * floor((iz + 1.0) / 1024.0);
    let x = i.x - 1024.0 * floor((i.x + 512.0) / 1024.0);
    let nx = select(x + 1.0, -512.0, x == 511.0);
    let k = vec4<f32>(x, nx, x + 57.0, nx + 57.0) + i.y*57.0;
    let a = fract(sin(k + 113.0 * iz) * 4375.23);
    let b = fract(sin(k + 113.0 * iz1) * 4375.23);
    let z = mix(a, b, f.z);
    return mix(mix(z.x, z.y, f.x), mix(z.z, z.w, f.x), f.y);
}
