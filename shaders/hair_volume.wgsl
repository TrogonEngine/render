// How deep a point lies in hair (hair.go, the DEEP_HAIR variant of
// lit.wgsl). Strands scatter light forwards, so what comes through takes on
// their colour: Zinke et al., "Dual Scattering Approximation for Fast
// Multiple Scattering in Hair", 2008. The counts lie at the end of ltc_table.
var<private> hair_home: vec4<f32>; // place in the cells, and the volume from 1, 0 for none
var<private> hair_depth: vec3<f32>; // hair in the way of the sun, of the surroundings and of the moon
var<private> hair_tau: f32; // in the way of the light being added

fn hair_row(v: u32, i: u32) -> vec4<f32> { return bitcast<vec4<f32>>(ltc_table[frame.hair_info.x+4u*v+i]); }

fn hair_cell(v: u32, c: vec3<u32>) -> vec4<f32> {
    let side = frame.hair_info.z;
    let i = c.x+side*(c.y+side*c.z)+v*side*side*side;
    let pair = ltc_table[frame.hair_info.x+16u+(i>>1u)];
    let w = select(pair.xy,pair.zw,(i&1u) != 0u);
    return vec4<f32>(unpack2x16float(w.x),unpack2x16float(w.y));
}

fn hair_find(world: vec3<f32>) {
    hair_home = vec4<f32>(0.0);
    hair_depth = vec3<f32>(0.0);
    let side = f32(frame.hair_info.z);
    let p = vec4<f32>(world,1.0);
    for (var v = 0u; v < frame.hair_info.y; v++) {
        let q = vec3<f32>(dot(hair_row(v,0u),p),dot(hair_row(v,1u),p),dot(hair_row(v,2u),p));
        if (any(q < vec3<f32>(0.0)) || any(q >= vec3<f32>(side))) { continue; }
        hair_home = vec4<f32>(q,f32(v+1u));
        // A quadratic B-spline hides the cells, also at the edge of the hair.
        let first = floor(q)-1.0;
        let f = fract(q);
        var wx = array<vec3<f32>,3>(0.5*(1.0-f)*(1.0-f),0.75-(f-0.5)*(f-0.5),0.5*f*f);
        var sum = vec4<f32>(0.0);
        for (var k = 0u; k < 27u; k++) {
            let o = vec3<f32>(f32(k%3u),f32(k/3u%3u),f32(k/9u));
            let c = first+o;
            if (any(c < vec3<f32>(0.0)) || any(c >= vec3<f32>(side))) { continue; }
            let cell = hair_cell(v,vec3<u32>(c));
            // Cells without hair know nothing: the skull must not darken the
            // hair that lies on it.
            if (cell.y < 0.0) { continue; }
            // The mean of what comes through, not of the hair in the way, or one
            // deep cell would darken the surface beside it.
            sum += vec4<f32>(exp(-0.5*cell.xyz),1.0)*(wx[k%3u].x*wx[k/3u%3u].y*wx[k/9u].z);
        }
        if (sum.w > 1e-4) { hair_depth = -2.0*log(max(sum.xyz/sum.w,vec3<f32>(1e-6))); }
        return;
    }
}

// hair_way turns a direction into cells a metre.
fn hair_way(dir: vec3<f32>) -> vec3<f32> {
    let v = u32(hair_home.w)-1u;
    return vec3<f32>(dot(hair_row(v,0u).xyz,dir),dot(hair_row(v,1u).xyz,dir),dot(hair_row(v,2u).xyz,dir));
}

// hair_exit is how many metres it is to the outside. Shadow maps see hair as
// solid, so they are asked there.
fn hair_exit(dir: vec3<f32>) -> f32 {
    if (hair_home.w == 0.0) { return 0.0; }
    let way = hair_way(dir);
    let far = select(vec3<f32>(0.0),vec3<f32>(f32(frame.hair_info.z)),way > vec3<f32>(0.0));
    let t = (far-hair_home.xyz)/select(way,vec3<f32>(1e-6),abs(way) < vec3<f32>(1e-6));
    return max(0.0,min(t.x,min(t.y,t.z)))+0.01;
}

// hair_march counts what is in the way of a lamp, with few steps.
fn hair_march(dir: vec3<f32>, reach: f32, spin: vec2<f32>) -> f32 {
    if (hair_home.w == 0.0) { return 0.0; }
    let way = hair_way(dir);
    let end = min(hair_exit(dir),reach);
    let cells = end*length(way);
    let steps = 14.0;
    let part = max(1.0,cells/steps);
    let d = normalize(way);
    var sum = 0.0;
    var t = part*(0.75+0.5*fract(spin.x*7.0+spin.y*3.0));
    for (var i = 0; i < 14 && t < cells; i++) {
        let q = hair_home.xyz+d*t;
        let side = f32(frame.hair_info.z);
        if (any(q < vec3<f32>(0.0)) || any(q >= vec3<f32>(side)) || sum > 24.0) { break; }
        sum += hair_cell(u32(hair_home.w)-1u,vec3<u32>(q)).w*part;
        t += part;
    }
    return sum;
}

// hair_albedo is the share of light that goes on after a strand.
fn hair_albedo(pigment: vec3<f32>) -> vec3<f32> {
    return 0.92*pow(clamp(pigment,vec3<f32>(0.0),vec3<f32>(1.0)),vec3<f32>(0.4));
}
