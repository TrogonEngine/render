#include "reflection_direction.wgsl"
// Include after frame.wgsl and lit_pass.wgsl. The fibre runs along the
// shaft. Visibility holds ambient occlusion and direct sun visibility.
// Integral of a periodic pulse. Subtract the endpoints of the pixel
// footprint to keep a stripe's mean coverage as it recedes.
fn plumage_integral(x: f32, duty: f32) -> f32 {
    return floor(x)*duty+min(fract(x),duty);
}

fn plumage_bars(phase: f32, span: f32, duty: f32) -> f32 {
    let x = phase*0.159154943+0.5*duty;
    let w = clamp(span*0.159154943,0.13,1.0);
    let mean = (plumage_integral(x+0.5*w,duty)-plumage_integral(x-0.5*w,duty))/w;
    return mix(mean,duty,smoothstep(0.55,1.0,w));
}

// Variance is the squared change in the interpolated normal per pixel.
// Broaden the lobe on fast-changing surfaces and conserve its energy.
fn plumage_filtered(base: vec3<f32>, n: vec3<f32>, eye: vec3<f32>, fibre: vec3<f32>,
                 visibility: vec2<f32>, sheen: f32, transmission: f32, variance: f32) -> vec3<f32> {
    let sun = -frame.sun_dir.xyz;
    let half_sum = sun+eye;
    let h = half_sum * inverseSqrt(max(dot(half_sum,half_sum),1e-6));
    let nl = dot(n,sun);
    let nv = clamp(dot(n,eye),0.0,1.0);
    let nh = clamp(dot(n,h),0.0,1.0);
    let irr = textureSampleLevel(env_irradiance,clamp_sampler,n,0,0.0).rgb*frame.env.x;
    let sky = textureSampleLevel(env_specular,clamp_sampler,reflected_direction(-eye,n),0,frame.env.z*0.44).rgb*frame.env.x;
    let sky_fill = mix(irr,vec3<f32>(dot(irr,vec3<f32>(0.23,0.68,0.09))),0.34);
    let ambient = (1.25*sky_fill+frame.sun_color.w*vec3<f32>(1.24,1.07,0.83))*visibility.x;
    let light = frame.sun_color.rgb*visibility.y;
    // The specular lobe is tighter along the shaft. Only the thin
    // vane transmits light, particularly when seen against the sun.
    let along = dot(h,fibre);
    let spread = 1.0+min(5.0,variance*16.0);
    let specular = pow(nh,10.0/spread)*exp(-36.0*along*along/spread)/spread;
    let through = transmission*max(0.0,-nl)*(0.31+0.82*pow(max(0.0,-dot(eye,sun)),5.0));
    let edge = pow(1.0-nv,4.0);
    let gloss = sky*visibility.x*(0.036+0.37*edge) + light*(specular*max(0.0,nl)+0.26*edge*max(0.0,dot(-eye,sun)));
    let facing = max(0.0,dot(-eye,sun));
    let upper = 0.25+0.75*max(n.y,0.0);
    let diffuse = base*(ambient+light*(1.42*max(0.0,nl)+through));
    // Cool sky fill and forward scattering across the fine outer fibres.
    // Direct sun follows the shadow map even at the silhouette.
    let loft = pow(1.0-nv,3.0)*upper;
    let fill = (0.56*irr+0.33*vec3<f32>(0.37,0.48,0.66)*frame.sun_color.w)*visibility.x;
    let scatter = mix(vec3<f32>(0.08),base,0.42)*facing*light;
    return diffuse+sheen*gloss + fill*(0.42*loft+base*(0.65+upper)) + scatter*(loft+0.19*upper);
}

fn plumage_light(base: vec3<f32>, n: vec3<f32>, eye: vec3<f32>, fibre: vec3<f32>,
                 visibility: vec2<f32>, sheen: f32, transmission: f32) -> vec3<f32> {
    return plumage_filtered(base,n,eye,fibre,visibility,sheen,transmission,0.0);
}

fn plumage_eye(base: vec3<f32>, n: vec3<f32>, eye: vec3<f32>, visibility: vec2<f32>) -> vec3<f32> {
    let ray = reflected_direction(-eye,n);
    let env = textureSampleLevel(env_specular,clamp_sampler,ray,0,0.0).rgb*frame.env.x;
    let fresnel = 0.038+0.22*pow(1.0-clamp(dot(eye,n),0.0,1.0),5.0);
    let sun = pow(max(0.0,dot(ray,-frame.sun_dir.xyz)),72.0);
    return (base+env*fresnel)*visibility.x+sun*frame.sun_color.rgb*visibility.y*0.46;
}
