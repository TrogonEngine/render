// Writes the ground tracks that trails.wgsl reads.
struct TrailPass {
    first: vec4<i32>,  // the first cell in the world, and how far that moved
    info: vec4<u32>,   // the first word of the map, cells a side, 1 to forget all, the first tile's word
    age: vec4<f32>,    // metres to fill, share of the relief that stays, metres of a cell
}
struct TrailPrint {
    way: vec4<f32>,    // ends of the way in metres from the first cell's corner
    turn: vec4<f32>,   // sine and cosine of the heading, half width, half length
    press: vec4<f32>,  // depth, rim, steepness, tread
    kind: vec4<u32>,   // shape, level
}
@group(0) @binding(0) var<uniform> trail: TrailPass;
@group(0) @binding(1) var<storage,read_write> trail_words: array<u32>;
// For each tile of 8 cells its place and the end of its prints in the list
// that follows the tiles.
@group(0) @binding(2) var<storage,read> trail_tiles: array<u32>;
@group(0) @binding(3) var<storage,read> trail_prints: array<TrailPrint>;

fn trail_word(c: vec2<i32>) -> u32 {
    let k = vec2<u32>(c+trail.first.xy)&vec2<u32>(trail.info.y-1u);
    return trail.info.x+2u*(k.y*trail.info.y+k.x);
}

// Forgets what the square left behind, and lets snow and wind fill the rest.
@compute @workgroup_size(8,8)
fn cs_trail_age(@builtin(global_invocation_id) id: vec3<u32>) {
    let c = vec2<i32>(id.xy);
    let at = trail_word(c);
    let old = c+trail.first.zw;
    if trail.info.z!=0u || any(old<vec2<i32>(0)) || any(old>=vec2<i32>(i32(trail.info.y))) {
        trail_words[at] = 0u;
        trail_words[at+1u] = 0u;
        return;
    }
    let state = trail_words[at+1u];
    if state==0u { return; }
    var h = bitcast<f32>(trail_words[at])*trail.age.y;
    // New snow hides the broken ground when it lies two centimetres deep. It
    // falls into a track and beside it, and rounds the rims.
    h = select(max(h-trail.age.x*0.25,0.0),min(h+trail.age.x,0.0),h<0.0);
    let broken = max(f32(state&0xffffu)/65535.0*trail.age.y-trail.age.x*50.0,min(abs(h)*20.0,f32(state&0xffffu)/65535.0));
    if abs(h)<0.0002 && broken<0.004 {
        trail_words[at] = 0u;
        trail_words[at+1u] = 0u;
        return;
    }
    trail_words[at] = bitcast<u32>(h);
    trail_words[at+1u] = (state&0xffff0000u)|max(u32(broken*65535.0),1u);
}

fn trail_hash(c: vec2<i32>) -> f32 {
    var x = u32(c.x)*0x9e3779b1u^u32(c.y)*0x85ebca77u;
    x = (x^(x>>15u))*0x2c1b3c6du;
    x = (x^(x>>12u))*0x297a2d39u;
    return f32((x^(x>>15u))>>8u)/16777216.0;
}

// Lumps of a few cells.
fn trail_lumps(p: vec2<f32>) -> f32 {
    let i = vec2<i32>(floor(p));
    let f = smoothstep(vec2<f32>(0.0),vec2<f32>(1.0),fract(p));
    return mix(mix(trail_hash(i),trail_hash(i+vec2<i32>(1,0)),f.x),mix(trail_hash(i+vec2<i32>(0,1)),trail_hash(i+vec2<i32>(1,1)),f.x),f.y);
}

fn trail_circle(p: vec2<f32>, at: f32, r: f32) -> f32 { return length(p-vec2<f32>(0.0,at))-r; }

// A shoe: a wide ball, a round heel and a narrow waist between them.
fn trail_sole(p: vec2<f32>, half: vec2<f32>) -> f32 {
    let s = p/half.y; // the length runs from -1 to 1, the toes at 1
    let wide = half.x/half.y;
    let bend = 0.12*wide*(1.0-s.y*s.y); // the inside is hollow
    let q = vec2<f32>(s.x+bend,s.y);
    let t = clamp((q.y+0.72)/1.3,0.0,1.0);
    let body = length(q-vec2<f32>(0.0,-0.72+1.3*t))-wide*(mix(0.74,1.0,smoothstep(0.35,0.95,t))-0.22*exp(-pow((t-0.38)/0.2,2.0)));
    return body*half.y;
}

@compute @workgroup_size(8,8)
fn cs_trail_press(@builtin(workgroup_id) group: vec3<u32>, @builtin(local_invocation_id) id: vec3<u32>) {
    let tiles = trail.info.w;
    let tile = group.x+group.y*256u;
    if tile>=tiles { return; }
    let place = trail_tiles[2u*tile];
    let last = trail_tiles[2u*tile+1u];
    var k = 0u;
    if tile>0u { k = trail_tiles[2u*tile-1u]; }
    let c = vec2<i32>(8u*vec2<u32>(place&0xffffu,place>>16u)+id.xy);
    let at = trail_word(c);
    var h = bitcast<f32>(trail_words[at]);
    var broken = f32(trail_words[at+1u]&0xffffu)/65535.0;
    var level = trail_words[at+1u]>>16u;
    let cell = trail.age.z;
    let world = vec2<f32>(c+trail.first.xy);
    let lump = trail_lumps(world*0.37)*0.6+trail_hash(c+trail.first.xy)*0.4-0.5;
    for (; k<last; k++) {
        let s = trail_prints[trail_tiles[2u*tiles+k]];
        let a = s.way.xy;
        let ab = s.way.zw-a;
        let p = (vec2<f32>(c)+0.5)*cell-a;
        var t = 0.0;
        if dot(ab,ab)>1e-10 { t = clamp(dot(p,ab)/dot(ab,ab),0.0,1.0); }
        let d = p-ab*t;
        // Across and along: at heading 0 forwards is -Z.
        let q = vec2<f32>(d.x*s.turn.y-d.y*s.turn.x,-d.x*s.turn.x-d.y*s.turn.y);
        let half = s.turn.zw;
        var far = 0.0; // from the outline, negative inside
        var press = s.press.x;
        if s.kind.x==0u {
            let r = half.x;
            let sunk = min(press,r);
            let contact = sqrt(max(2.0*r*sunk-sunk*sunk,1e-6));
            far = length(q)-contact;
            press -= r-sqrt(max(r*r-min(dot(q,q),contact*contact),0.0));
        } else if s.kind.x==1u {
            let o = abs(q)-half+0.15*half.x;
            far = length(max(o,vec2<f32>(0.0)))+min(max(o.x,o.y),0.0)-0.15*half.x;
            if s.press.w>0.0 {
                // Lugs in a V. They belong to the ground, so a wheel that
                // rolls leaves them in place.
                let along = -dot((vec2<f32>(c+(trail.first.xy&vec2<i32>(0xffff)))+0.5)*cell,s.turn.xy);
                let lug = sin((along+abs(q.x)*0.7)*6.2831853/s.press.w);
                press *= 0.86+0.14*smoothstep(-0.35,0.35,lug);
            }
        } else {
            far = trail_sole(q,half);
            press *= 0.85+0.15*smoothstep(-0.2,-0.9,q.y/half.y)+0.1*smoothstep(0.1,0.5,q.y/half.y);
        }
        far += lump*0.9*cell;
        let rim = s.press.y;
        let width = max(rim*1.4,1.6*cell);
        if far<0.0 {
            // The sides stand as steep as the ground allows.
            let floor_at = -press*(1.0+0.06*lump);
            h = min(h,max(floor_at,far*s.press.z));
            broken = max(broken,1.0);
            level = s.kind.y;
        } else if far<5.0*width {
            let x = far/width;
            let bank = rim*x*(exp(1.0-x)-exp(-4.0))*(1.0+0.9*lump);
            // A bank does not grow inside an older track.
            h = max(h,mix(h,bank,smoothstep(-0.5*s.press.x-0.001,0.0,h)));
            broken = max(broken,0.55*(exp(-x*0.8)-exp(-4.0))*min(1.0,0.4+rim*60.0));
            level = s.kind.y;
        }
    }
    trail_words[at] = bitcast<u32>(h);
    trail_words[at+1u] = (level<<16u)|u32(clamp(broken,0.0,1.0)*65535.0);
}
