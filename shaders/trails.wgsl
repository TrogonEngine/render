// Ground tracks (trails.go), kept at the end of ltc_table: two words a cell,
// the height in metres, then how broken the ground is and its level. The map
// wraps around, so moving with the camera copies nothing. Before it 32 by 32
// bits say which parts hold any track: most pixels need no more than that.
struct TrailMap {
    area: vec4<f32>,
    info: vec4<u32>,
    look: vec4<f32>,
}
struct Track {
    height: f32, // metres above the untouched ground
    broken: f32, // 0 to 1
    slope: vec2<f32>, // of the height, along X and Z
}

fn trail_cell(map: TrailMap, c: vec2<i32>, level: i32) -> vec2<f32> {
    let k = (vec2<u32>(c)+map.info.yz) & vec2<u32>(map.info.w-1u);
    let i = k.y*map.info.w+k.x;
    let pair = ltc_table[map.info.x+(i>>1u)];
    let raw = select(pair.xy,pair.zw,(i&1u)!=0u);
    if raw.y==0u { return vec2<f32>(0.0); }
    // Tracks on a bridge do not show on the road below it.
    let apart = (level-i32(raw.y>>16u))<<16u>>16u;
    if abs(apart)>16 { return vec2<f32>(0.0); }
    return vec2<f32>(bitcast<f32>(raw.x),f32(raw.y&0xffffu)/65535.0);
}

// trail_at filters with a cubic B-spline: its slope has no steps, which a
// highlight on wet mud would show. depth is that of the soft layer.
fn trail_at(map: TrailMap, world: vec3<f32>, depth: f32) -> Track {
    var out = Track(0.0,0.0,vec2<f32>(0.0));
    if map.info.w==0u { return out; }
    let side = f32(map.info.w);
    let q = (world.xz-map.area.xy)*map.area.z-0.5;
    let edge = min(min(q.x,q.y),side-1.0-max(q.x,q.y))-2.0;
    if edge<=0.0 { return out; }
    let first = floor(q);
    let part = ((vec2<u32>(first)+map.info.yz)&vec2<u32>(map.info.w-1u))*32u/map.info.w;
    if (ltc_table[map.info.x-8u+(part.y>>2u)][part.y&3u]>>part.x&1u)==0u { return out; }
    let f = q-first;
    let g = 1.0-f;
    var wx = array<f32,4>(g.x*g.x*g.x/6.0,(4.0+f.x*f.x*(3.0*f.x-6.0))/6.0,(4.0+g.x*g.x*(3.0*g.x-6.0))/6.0,f.x*f.x*f.x/6.0);
    var wy = array<f32,4>(g.y*g.y*g.y/6.0,(4.0+f.y*f.y*(3.0*f.y-6.0))/6.0,(4.0+g.y*g.y*(3.0*g.y-6.0))/6.0,f.y*f.y*f.y/6.0);
    var dx = array<f32,4>(-0.5*g.x*g.x,0.5*f.x*(3.0*f.x-4.0),-0.5*g.x*(3.0*g.x-4.0),0.5*f.x*f.x);
    var dy = array<f32,4>(-0.5*g.y*g.y,0.5*f.y*(3.0*f.y-4.0),-0.5*g.y*(3.0*g.y-4.0),0.5*f.y*f.y);
    let level = i32(floor((world.y+map.look.x)*16.0));
    for (var j = 0; j<4; j++) {
        for (var i = 0; i<4; i++) {
            var c = trail_cell(map,vec2<i32>(first)+vec2<i32>(i-1,j-1),level);
            c.x = max(c.x,-depth);
            out.height += c.x*wx[i]*wy[j];
            out.broken += c.y*wx[i]*wy[j];
            out.slope += c.x*vec2<f32>(dx[i]*wy[j],wx[i]*dy[j]);
        }
    }
    let fade = min(edge*8.0/side,1.0);
    out.height *= fade;
    out.broken *= fade;
    out.slope *= fade*map.area.z;
    return out;
}
