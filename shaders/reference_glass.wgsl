// The optional dielectric record follows the twelve coverage words.
// Slot zero denotes the surrounding air.
fn ref_glass(h: Hit) -> u32 {
    let header = rt_instances[h.inst].offsets.w;
    if header == 0u { return 0u; }
    return select(0u, header + 12u, (rt_coverage[header + 6u] & 0x40000000u) != 0u);
}

// Whether the material casts no shadows (MaterialDesc.NoCastShadows). Only
// set while traced lighting, caustics or a scene reference need it.
fn ref_shadowless(h: Hit) -> bool {
    let header = rt_instances[h.inst].offsets.w;
    return header != 0u && (rt_coverage[header + 6u] & 0x10000000u) != 0u;
}

fn ref_value(i: u32) -> f32 {
    return bitcast<f32>(rt_coverage[i]);
}

// The zero basis is the RGB integrator. Evaluate spectra before multiplying
// independent filters, particularly for the light and its shadow.
fn ref_spectrum(rgb: vec3<f32>, basis: vec3<f32>) -> vec3<f32> {
    if any(basis > vec3<f32>(0.0)) { return vec3<f32>(dot(rgb, basis)); }
    return rgb;
}

fn ref_ior(g: u32, nm: f32) -> f32 {
    if g == 0u { return 1.0; }
    let nd = ref_value(g);
    if nm == 0.0 { return nd; }
    // Two-term Cauchy fit to the F, d and C lines (KHR_materials_dispersion).
    return max(1.0, nd + ref_value(g + 1u) * (523655.0 / (nm * nm) - 1.5168));
}

fn ref_absorption(g: u32, distance: f32, basis: vec3<f32>) -> vec3<f32> {
    let sigma = vec3<f32>(ref_value(g+4u), ref_value(g+5u), ref_value(g+6u));
    return exp(-distance * ref_spectrum(sigma, basis));
}

fn ref_transmission(g: u32, mr: vec3<f32>) -> f32 {
    let mapped = (rt_coverage[g-6u] & 0x20000000u) != 0u;
    return ref_value(g+3u) * select(1.0, mr.r, mapped);
}

// Return unpolarized dielectric reflectance and the transmitted cosine.
// eta is the incident index divided by the transmitted index.
fn ref_fresnel(c: f32, eta: f32, sheet: bool) -> vec2<f32> {
    if eta == 1.0 { return vec2<f32>(0.0, c); }
    let sin2 = eta*eta * max(0.0, 1.0 - c*c);
    if sin2 >= 1.0 { return vec2<f32>(1.0, 0.0); }
    let t = sqrt(1.0 - sin2);
    let s = (eta*c-t) / (eta*c+t);
    let p = (c-eta*t) / (c+eta*t);
    let r = 0.5 * (s*s + p*p);
    // Combine the two parallel faces and repeated internal reflections.
    return vec2<f32>(select(r, 2.0*r/(1.0+r), sheet), t);
}

// Alpha is surface coverage, separate from optical transmission. Ignore
// other forward blends just as primary_hit does for the guide buffers.
fn ref_hit(o: vec3<f32>, d: vec3<f32>, pixel: vec2<u32>, seed: u32, medium: u32) -> Hit {
    var distance = 0.0;
    for (var layer = 0u; layer < 24u && distance < RT_FAR; layer++) {
        var h = raw_trace(o + d*distance, d, RT_FAR-distance, false);
        if !h.hit { break; }
        h.t += distance;
        let mask = hit_coverage(h);
        if mask.y >= 0.0 {
            if mask.x > 0.0 { return h; }
        } else {
            let g = ref_glass(h);
            if g != 0u && (medium == g || hash2(pixel,seed+layer*137u).x < mask.x) { return h; }
        }
        distance = past_hit(h.t);
    }
    return Hit(RT_FAR, 0u, 0u, false, vec2<f32>(0.0));
}

// Direct light connections stay straight. Account for Fresnel losses,
// tint and attenuation along the shadow segment, without focusing caustics.
fn ref_visibility(o: vec3<f32>, d: vec3<f32>, reach: f32, nm: f32, basis: vec3<f32>) -> vec3<f32> {
    if rt_coverage[0] == 0u { return vec3<f32>(visibility(o,d,reach,false)); }
    var distance = 0.0;
    var transmittance = vec3<f32>(1.0);
    var entry = 0.0;
    for (var layer = 0u; layer < 24u && distance < reach; layer++) {
        let h = raw_trace(o+d*distance,d,reach-distance,false);
        if !h.hit { break; }
        if ref_shadowless(h) {
            distance = past_hit(distance+h.t);
            continue;
        }
        let mask = hit_coverage(h);
        let g = ref_glass(h);
        var filter_rgb = vec3<f32>(0.0);
        if g != 0u && mask.x > 0.0 {
            let ior = ref_ior(g,nm);
            let thickness = ref_value(g+2u);
            let sheet = thickness >= 0.0;
            let cosine = clamp(-dot(hit_normal(h),d),-1.0,1.0);
            let entering = cosine >= 0.0 || sheet;
            // Straight light connections give the exterior direction at
            // both faces. Evaluate the exit in reverse by reciprocity.
            // Using this angle inside the glass would cause false TIR.
            let f = ref_fresnel(abs(cosine),1.0/ior,sheet);
            filter_rgb = vec3<f32>(1.0-f.x);
            if entering {
                let tint = rt_instances[h.inst].albedo.rgb * surface_color(h).rgb * ray_map(h,7u,1u);
                filter_rgb *= ref_spectrum(tint,basis) * ref_transmission(g,ray_map(h,9u,2u));
                if !sheet { entry = distance+h.t; }
            }
            if sheet || !entering {
                let path = select(max(0.0,distance+h.t-entry),thickness/max(f.y,0.00001),sheet);
                filter_rgb *= ref_absorption(g,path,basis);
            }
        }
        transmittance *= mix(vec3<f32>(1.0), filter_rgb, mask.x);
        if all(transmittance < vec3<f32>(0.0001)) { break; }
        distance = past_hit(distance+h.t);
    }
    return transmittance;
}
