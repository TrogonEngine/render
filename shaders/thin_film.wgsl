// Light reflected by a film thin enough for the waves from its two faces
// to interfere (Belcour and Barla 2017, as in glTF's
// KHR_materials_iridescence). The film lies under air.

// The eye's response to a wave of the given path difference in metres and
// phase shift, in linear RGB. It fades as the path grows.
fn film_response(path: f32, shift: vec3<f32>) -> vec3<f32> {
    let phase = 2.0 * PI * path;
    let height = vec3<f32>(5.4856e-13, 4.4201e-13, 5.2481e-13);
    let place = vec3<f32>(1.6810e6, 1.7953e6, 2.2084e6);
    let width = vec3<f32>(4.3278e9, 9.3046e9, 6.6121e9);
    var xyz = height * sqrt(2.0 * PI * width) * cos(place * phase + shift) * exp(-phase * phase * width);
    xyz.x += 9.7470e-14 * sqrt(2.0 * PI * 4.5282e9) * cos(2.2399e6 * phase + shift.x) * exp(-4.5282e9 * phase * phase);
    xyz = xyz / 1.0685e-7;
    return vec3<f32>(dot(xyz, vec3<f32>(3.2404542, -1.5371385, -0.4985314)),
        dot(xyz, vec3<f32>(-0.9692660, 1.8760108, 0.0415560)),
        dot(xyz, vec3<f32>(0.0556434, -0.2040259, 1.0572252)));
}

// film_fresnel is the share of light a surface with reflectance f0 at
// normal incidence reflects through the film.
fn film_fresnel(cosine: f32, f0: vec3<f32>, film: vec4<f32>) -> vec3<f32> {
    let one = vec3<f32>(1.0);
    // A film that thins out to nothing leaves the surface as it was.
    let ior = mix(1.0, film.y, smoothstep(0.0, 30.0, film.z));
    let inner = sqrt(max(0.0, 1.0 - (1.0 - cosine * cosine) / (ior * ior)));
    let r = (ior - 1.0) / (ior + 1.0);
    let top = r * r + (1.0 - r * r) * pow(1.0 - cosine, 5.0);
    let through = 1.0 - top;
    let root = sqrt(clamp(f0, vec3<f32>(0.0), vec3<f32>(0.9999)));
    let base = (one + root) / (one - root);
    let q = (base - ior) / (base + ior);
    let bottom = f_schlick(q * q, inner);
    // Reflection off a denser medium turns the wave by half a period.
    let shift = vec3<f32>(PI) + select(vec3<f32>(0.0), vec3<f32>(PI), base < vec3<f32>(ior));
    let path = 2.0 * ior * film.z * 1e-9 * inner;
    let both = clamp(top * bottom, vec3<f32>(1e-5), vec3<f32>(0.9999));
    let bounce = sqrt(both);
    let sum = through * through * bottom / (one - both);
    var light = vec3<f32>(top) + sum;
    var wave = sum - vec3<f32>(through);
    for (var m = 1; m <= 2; m++) {
        wave *= bounce;
        light += wave * 2.0 * film_response(f32(m) * path, f32(m) * shift);
    }
    return clamp(light, vec3<f32>(0.0), one);
}

// film_f0 folds the film into the reflectance the other lighting code
// takes. It is exact for a mirror seen at this angle.
fn film_f0(cosine: f32, f0: vec3<f32>, film: vec4<f32>) -> vec3<f32> {
    let edge = min(pow(1.0 - cosine, 5.0), 0.9999);
    let facing = (film_fresnel(cosine, f0, film) - edge) / (1.0 - edge);
    return mix(f0, clamp(facing, vec3<f32>(0.0), vec3<f32>(1.0)), film.x);
}
