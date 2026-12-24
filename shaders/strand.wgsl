// A cylinder scatters along cones about the fibre axis, irrespective of
// which way the triangles of a card face. Model surface reflection (R),
// through-transmission (TT) and a single internal reflection (TRT) with
// separate longitudinal widths and cuticle shifts.
fn strand_lobe(angle: f32, sigma: f32) -> f32 {
    let x = angle / sigma;
    return 0.39894228 * exp(-0.5*x*x) / sigma;
}

fn strand_light(axis: vec3<f32>, v: vec3<f32>, l: vec3<f32>, radiance: vec3<f32>,
                pigment: vec3<f32>, f0: vec3<f32>, rough: f32) -> vec3<f32> {
    let sl = clamp(dot(l,axis),-1.0,1.0);
    let sv = clamp(dot(v,axis),-1.0,1.0);
    let cl = sqrt(max(0.0,1.0-sl*sl));
    let cv = sqrt(max(0.0,1.0-sv*sv));
    let azimuth = clamp((dot(v,l)-sl*sv)/max(1e-5,cl*cv),-1.0,1.0);
    let front = 0.5+0.5*azimuth;
    let h = 0.5*(asin(sl)+asin(sv));
    let width = max(0.055,rough*rough*0.75);
    let tilt = 0.035;
    let r = strand_lobe(h+2.0*tilt,width)*sqrt(front);
    let tt = strand_lobe(h-tilt,width*0.75)*pow(1.0-front,5.0);
    let trt = strand_lobe(h-4.0*tilt,width*1.8)*front;
    let half_cos = sqrt(clamp(0.5+0.5*dot(v,l),0.0,1.0));
    let fresnel = f_schlick(f0,half_cos);
    // The transmission path crosses both interfaces. At grazing views
    // along the axis the longer path attenuates more light.
    let entry = f_schlick(f0,cl);
    let exit = f_schlick(f0,cv);
    let path = 1.0/max(0.35,0.5*(cl+cv));
    let dye = clamp(pigment,vec3<f32>(0.0),vec3<f32>(1.0));
    let attenuation = pow(dye,vec3<f32>(0.5*path));
    let through = (1.0-entry)*(1.0-exit)*attenuation;
    let single = fresnel*r + through*(tt + entry*attenuation*trt);
    let multiple = dye*(0.18+0.32*front);
#ifdef DEEP_HAIR
    // What passed strands is wider and has their colour.
    let straight = exp(-hair_tau);
    let bent = exp(-hair_tau*(vec3<f32>(1.0)-hair_albedo(pigment)))-straight;
    let glow = attenuation*strand_lobe(h-tilt,max(0.3,width*3.0))*(1.0-front)*(1.0-front);
    return radiance*cl*((single+multiple)*straight+(glow+multiple)*bent);
#else
    return radiance * cl * (single + multiple);
#endif
}
