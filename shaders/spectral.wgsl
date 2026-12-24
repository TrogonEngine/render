// CIE 1931 2 degree observer, 400..700 nm every 20 nm (CIE 018:2019,
// table 6, doi:10.25039/CIE.DS.xvudnb9b). Integrate at a single
// wavelength per path. Reconstruct unmeasured spectra with broad,
// nonnegative linear hats that sum to one for a neutral reflector.
fn spectral_basis(band: u32) -> vec3<f32> {
    let nm = 400.0+20.0*f32(band);
    let red = clamp((nm-540.0)/80.0,0.0,1.0);
    let blue = clamp((540.0-nm)/80.0,0.0,1.0);
    return vec3<f32>(red,1.0-red-blue,blue);
}

fn spectral_response(band: u32) -> vec3<f32> {
    var cmf = array<vec3<f32>,16>(
        vec3<f32>(0.01431000,0.00039600,0.06785000),
        vec3<f32>(0.13438000,0.00400000,0.64560000),
        vec3<f32>(0.34828000,0.02300000,1.74706000),
        vec3<f32>(0.29080000,0.06000000,1.66920000),
        vec3<f32>(0.09564000,0.13902000,0.81295000),
        vec3<f32>(0.00490000,0.32300000,0.27200000),
        vec3<f32>(0.06327000,0.71000000,0.07825000),
        vec3<f32>(0.29040000,0.95400000,0.02030000),
        vec3<f32>(0.59450000,0.99500000,0.00390000),
        vec3<f32>(0.91630000,0.87000000,0.00165000),
        vec3<f32>(1.06220000,0.63100000,0.00080000),
        vec3<f32>(0.85445000,0.38100000,0.00019000),
        vec3<f32>(0.44790000,0.17500000,0.00002000),
        vec3<f32>(0.16490000,0.06100000,0.00000000),
        vec3<f32>(0.04677000,0.01700000,0.00000000),
        vec3<f32>(0.01135900,0.00410200,0.00000000));
    // 16 * inverse(sum outer(cmf, spectral_basis)) calibrates the
    // observer to the engine primaries and divides by the sampling PDF.
    let xyz = cmf[band];
    return vec3<f32>(
        dot(xyz,vec3<f32>(7.80881870,-3.82592591,-0.98551019)),
        dot(xyz,vec3<f32>(-4.70950134,7.68378416,0.01151436)),
        dot(xyz,vec3<f32>(0.40201404,-0.66065900,3.26818389)));
}
