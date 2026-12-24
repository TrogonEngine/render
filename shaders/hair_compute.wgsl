// Finds how much hair the light of the sun, of the moon and of the
// surroundings passes on its way to each cell (hair.go).
struct HairPass {
    info: vec4<u32>, // the first word of the volume in the table, cells a side
    sun: vec4<f32>,  // the way to the light in cells, w: 0 for none
    moon: vec4<f32>,
}
@group(0) @binding(0) var<uniform> hair: HairPass;
@group(0) @binding(1) var<storage, read_write> cells: array<u32>; // hair and solid things
@group(0) @binding(2) var<storage, read_write> hair_words: array<u32>;

fn cell_of(c: vec3<i32>) -> u32 {
    let side = i32(hair.info.y);
    return u32(c.x+side*(c.y+side*c.z));
}

@compute @workgroup_size(8,8)
fn cs_hair_clear(@builtin(global_invocation_id) id: vec3<u32>) {
    let i = 2u*cell_of(vec3<i32>(id));
    cells[i] = 0u;
    cells[i+1u] = 0u;
}

fn thick(c: vec3<i32>, channel: u32) -> f32 {
    if (any(c < vec3<i32>(0)) || any(c >= vec3<i32>(i32(hair.info.y)))) { return 0.0; }
    return f32(cells[2u*cell_of(c)+channel])/65536.0;
}

// None of the skin in the first cell is in the way, as the hair grows from it.
// Of the hair there it is a half, but no more than a camera sees through: what
// can be seen lies at the surface, and cells are too coarse to tell.
fn passed(c: vec3<i32>, dir: vec3<f32>, longest: i32, smoothly: bool) -> f32 {
    let side = f32(hair.info.y);
    var sum = min(0.5*thick(c,0u),0.6);
    for (var i = 1; i < longest; i++) {
        let q = vec3<f32>(c)+dir*f32(i); // from the middle of the first cell
        if (any(q < vec3<f32>(-0.5)) || any(q >= vec3<f32>(side-0.5)) || sum > 24.0) { break; }
        if (smoothly) {
            // Whole steps between cells would show as stripes.
            let first = floor(q);
            let f = q-first;
            for (var k = 0u; k < 8u; k++) {
                let o = vec3<f32>(f32(k&1u),f32(k>>1u&1u),f32(k>>2u));
                let w = mix(vec3<f32>(1.0)-f,f,o);
                sum += thick(vec3<i32>(first+o),0u)*w.x*w.y*w.z;
            }
        } else {
            sum += thick(vec3<i32>(floor(q+0.5)),0u);
        }
        if (i > 1) { sum += thick(vec3<i32>(floor(q+0.5)),1u); }
    }
    return min(sum,32.0);
}

@compute @workgroup_size(4,4,4)
fn cs_hair_solve(@builtin(global_invocation_id) id: vec3<u32>) {
    let c = vec3<i32>(id);
    let i = cell_of(c);
    let at = hair.info.x+2u*i;
    let own = f32(cells[2u*i])/65536.0;
    let density = min(own+f32(cells[2u*i+1u])/65536.0,32.0);
    if (cells[2u*i] == 0u) {
        // No hair looks here: a negative share marks it.
        hair_words[at] = pack2x16float(vec2<f32>(0.0,-1.0));
        hair_words[at+1u] = pack2x16float(vec2<f32>(0.0,density));
        return;
    }
    let longest = i32(hair.info.y)*2;
    var sun = 0.0;
    var moon = 0.0;
    if (hair.sun.w > 0.0) { sun = passed(c,hair.sun.xyz,longest,true); }
    if (hair.moon.w > 0.0) { moon = passed(c,hair.moon.xyz,longest,true); }
    // The mean of what comes through from the sides and corners of a cube.
    // Half of them are dark at any surface, which counts as open.
    var open = 0.0;
    for (var k = 0u; k < 14u; k++) {
        var dir = vec3<f32>(0.0);
        if (k < 6u) {
            dir[k>>1u] = select(-1.0,1.0,(k&1u) != 0u);
        } else {
            dir = (vec3<f32>(f32(k&1u),f32(k>>1u&1u),f32(k>>2u&1u))*2.0-1.0)*0.57735;
        }
        open += exp(-0.5*passed(c,dir,16,false))/7.0;
    }
    hair_words[at] = pack2x16float(vec2<f32>(sun,-2.0*log(clamp(open,1e-6,1.0))));
    hair_words[at+1u] = pack2x16float(vec2<f32>(moon,density));
}
