// Each workgroup integrates one probe. A depth-first tree can be walked
// without per-ray stack memory by jumping to escape on a box miss.
struct Node {
    lo: vec3<f32>, escape: u32,
    hi: vec3<f32>, first: u32,
    count: u32, pad0: u32, pad1: u32, pad2: u32,
};
struct Triangle {
    a: vec3<f32>, source: u32, e1: vec3<f32>, material: u32, e2: vec3<f32>, uv: u32,
    albedo: vec3<f32>, opacity: f32, emission: vec3<f32>, cutoff: f32,
};
struct Lamp {
    position_range2: vec4<f32>,
    color_intensity: vec4<f32>,
    direction_outer: vec4<f32>,
    cone: vec4<f32>,
};
struct Settings {
    lo: vec3<f32>, start: u32,
    hi: vec3<f32>, budget: u32,
    res: vec3<u32>, rays: u32,
    sun: vec3<f32>, bounces: u32,
    color: vec3<f32>, nodes: u32,
    lamps: array<Lamp>,
};
struct SH { red: vec4<f32>, green: vec4<f32>, blue: vec4<f32>, };
struct Hit { index: u32, distance: f32, alpha: f32, albedo: vec3<f32>, emission: vec3<f32>, };

@group(0) @binding(0) var<storage,read> cfg: Settings;
@group(0) @binding(1) var<storage,read> nodes: array<Node>;
@group(0) @binding(2) var<storage,read> triangles: array<Triangle>;
@group(0) @binding(3) var<storage,read> dirs: array<vec4<f32>>;
@group(0) @binding(4) var<storage,read> base: array<SH>;
@group(0) @binding(5) var<storage,read> maps: array<u32>;
@group(0) @binding(6) var<storage,read_write> probes: array<SH>;

const MISS: u32 = 0xffffffffu;
const FAR: f32 = 3e38;
const PI: f32 = 3.141592653589793;

fn intersects(n: Node, o: vec3<f32>, d: vec3<f32>, limit: f32) -> bool {
    let parallel = d == vec3<f32>(0.0);
    if (any(parallel & ((o < n.lo) | (o > n.hi)))) { return false; }
    let safe = select(d, vec3<f32>(1.0), parallel);
    let a = (n.lo - o) / safe;
    let b = (n.hi - o) / safe;
    let nearT = select(min(a,b), vec3<f32>(0.0), parallel);
    let farT = select(max(a,b), vec3<f32>(limit), parallel);
    return max(0.0,max(nearT.x,max(nearT.y,nearT.z))) <= min(limit,min(farT.x,min(farT.y,farT.z)));
}

const MAX_LAYERS: u32 = 16u;
const NO_SHADOW: u32 = 0x80000000u;

fn texel(image: u32, xy: vec2<u32>) -> vec4<f32> {
    let packed = maps[image + 3u + xy.y * maps[image] + xy.x];
    let b = vec4<u32>(packed,packed>>8u,packed>>16u,packed>>24u) & vec4<u32>(255u);
    let raw = vec4<f32>(b) * (1.0/255.0);
    if (maps[image+2u] == 0u) { return raw; }
    return vec4<f32>(bitcast<f32>(maps[b.x]), bitcast<f32>(maps[b.y]), bitcast<f32>(maps[b.z]), raw.a);
}

fn sampleMap(image: u32, uv: vec2<f32>) -> vec4<f32> {
    if (image == 0u) { return vec4<f32>(1.0); }
    let size = vec2<u32>(maps[image],maps[image+1u]);
    let p = fract(uv) * vec2<f32>(size) - 0.5;
    let a = vec2<u32>(vec2<i32>(floor(p)) + vec2<i32>(size)) % size;
    let b = (a + vec2<u32>(1u)) % size;
    let f = fract(p);
    return mix(mix(texel(image,a),texel(image,vec2<u32>(b.x,a.y)),f.x),
               mix(texel(image,vec2<u32>(a.x,b.y)),texel(image,b),f.x),f.y);
}

fn coord(i: u32) -> vec2<f32> {
    return bitcast<vec2<f32>>(vec2<u32>(maps[i],maps[i+1u]));
}

fn shade(t: Triangle, u: f32, v: f32, shadow: bool) -> Hit {
    var h = Hit(MISS,0.0,t.opacity,t.albedo,t.emission);
    let m = t.material & ~NO_SHADOW;
    if (m != 0u && (!shadow || t.cutoff != 0.0)) {
        var uv = vec2<f32>(0.0);
        if (t.uv != 0u) {
            uv = (1.0-u-v)*coord(t.uv) + u*coord(t.uv+2u) + v*coord(t.uv+4u);
        }
        let color = sampleMap(maps[m],uv);
        if (t.cutoff != 0.0) { h.alpha *= color.a; }
        if (!shadow) {
            let metal = bitcast<f32>(maps[m+3u])*sampleMap(maps[m+2u],uv).b;
            h.albedo *= color.rgb*(1.0-metal);
            h.emission *= sampleMap(maps[m+1u],uv).rgb;
        }
    }
    if (t.cutoff>0.0) { h.alpha = select(0.0,1.0,h.alpha>=t.cutoff); }
    h.alpha = min(1.0,h.alpha);
    return h;
}

fn closest(o: vec3<f32>, d: vec3<f32>, near: f32, limit: f32, skip: u32, shadow: bool) -> Hit {
    var hit = Hit(MISS,limit,0.0,vec3<f32>(0.0),vec3<f32>(0.0));
    var source = MISS;
    var i = 0u;
    while (i < cfg.nodes) {
        let n = nodes[i];
        if (!intersects(n,o,d,hit.distance)) {
            i = n.escape;
            continue;
        }
        i++;
        for (var j = n.first; j < n.first+n.count; j++) {
            if (j == skip) { continue; }
            let t = triangles[j];
            if (shadow && (t.material & NO_SHADOW)!=0u) { continue; }
            let h = cross(d,t.e2.xyz);
            let det = dot(t.e1.xyz,h);
            if (det == 0.0) { continue; }
            let p = o - t.a.xyz;
            let u = dot(p,h)/det;
            let q = cross(p,t.e1.xyz);
            let v = dot(d,q)/det;
            let dist = dot(t.e2.xyz,q)/det;
            if (u >= 0.0 && v >= 0.0 && u+v <= 1.0 && dist > near && dist < limit &&
                (dist < hit.distance || (dist == hit.distance && t.source < source))) {
                let candidate = shade(t,u,v,shadow);
                if (candidate.alpha > 0.0) {
                    source = t.source;
                    hit = candidate;
                    hit.index = j;
                    hit.distance = dist;
                }
            }
        }
    }
    return hit;
}

fn visibility(o: vec3<f32>, d: vec3<f32>, limit: f32, skip: u32) -> f32 {
    var tr = 1.0;
    var near = 1e-5;
    for (var layer=0u; layer<MAX_LAYERS; layer++) {
        let h = closest(o,d,near,limit,skip,true);
        if (h.index == MISS) {return tr;}
        if (h.alpha >= 1.0) {return 0.0;}
        tr *= 1.0-h.alpha;
        near = h.distance;
    }
    return 0.0;
}

fn direct(accumulated: vec3<f32>, pos: vec3<f32>, n: vec3<f32>, throughput: vec3<f32>, skip: u32) -> vec3<f32> {
    var sum = accumulated;
    if (dot(n,cfg.sun)>0.0 && any(cfg.color>vec3<f32>(0.0))) {
        let tr = visibility(pos,cfg.sun,FAR,skip);
        sum += throughput * cfg.color * (tr * dot(n,cfg.sun) / PI);
    }
    for (var j = 0u; j < arrayLength(&cfg.lamps); j++) {
        let l = cfg.lamps[j];
        let delta = l.position_range2.xyz-pos;
        let d2 = dot(delta,delta);
        if (d2 <= 0.0 || d2 >= l.position_range2.w || dot(n,delta) <= 0.0) { continue; }
        let distance = sqrt(d2);
        let light = delta / distance;
        let f = d2 / l.position_range2.w;
        var window = 1.0 - f*f;
        if (l.cone.x > 0.0) {
            window *= clamp((-dot(light,l.direction_outer.xyz)-l.direction_outer.w)*l.cone.x,0.0,1.0);
        }
        if (window <= 0.0) { continue; }
        let tr = visibility(pos,light,distance,skip);
        let gain = tr*dot(n,light)*l.color_intensity.w*window*window/(PI*max(1e-4,d2));
        sum += throughput*l.color_intensity.xyz*gain;
    }
    return sum;
}

fn path(origin: vec3<f32>, dir: vec3<f32>, index: u32) -> vec3<f32> {
    var o = origin;
    var d = dir;
    var skip = MISS;
    var seed = index;
    var sum = vec3<f32>(0.0);
    var throughput = vec3<f32>(1.0);
    for (var depth = 0u; depth < cfg.bounces; depth++) {
        var near = 1e-5;
        var remaining = 1.0;
        let choice = f32((seed*2654435769u+1013904223u)>>8u)*(1.0/16777216.0);
        var next = vec3<f32>(0.0);
        var pos = vec3<f32>(0.0);
        var n = vec3<f32>(0.0);
        var selected = MISS;
        for (var layer=0u; layer<MAX_LAYERS; layer++) {
            let h = closest(o,d,near,FAR,skip,false);
            if (h.index == MISS) { break; }
            let t = triangles[h.index];
            let at = o+d*h.distance;
            var normal = normalize(cross(t.e1,t.e2));
            if (dot(normal,d)>0.0) { normal = -normal; }
            let reflected = throughput*h.albedo;
            let weight = remaining*h.alpha;
            sum += throughput*h.emission*weight;
            if (any(reflected!=vec3<f32>(0.0))) {sum = direct(sum,at,normal,reflected*weight,h.index);}
            remaining *= 1.0-h.alpha;
            if (selected==MISS && choice>=remaining) {
                selected = h.index;
                next = reflected;
                pos = at;
                n = normal;
            }
            if (remaining==0.0) { break; }
            near = h.distance;
        }
        if (selected==MISS || all(next==vec3<f32>(0.0)) || depth+1u == cfg.bounces) { break; }
        throughput = next;
        seed = seed*1664525u+1013904223u;
        let bounce = n + dirs[(seed>>8u)%cfg.rays].xyz;
        if (dot(bounce,bounce)<1e-10) {break;}
        o = pos;
        d = normalize(bounce);
        skip = selected;
    }
    return sum;
}

var<workgroup> partial: array<SH,64>;
fn project(c: vec4<f32>) -> vec4<f32> {
    let amplitude = sqrt(3.0*dot(c.yzw,c.yzw));
    return vec4<f32>(c.x,c.yzw * min(1.0,c.x/max(amplitude,1e-30))) * (4.0*PI/f32(cfg.rays));
}

@compute @workgroup_size(64)
fn main(@builtin(workgroup_id) group: vec3<u32>, @builtin(local_invocation_index) lane: u32) {
    let slot = group.x+256u*group.y;
    let r = cfg.res;
    let k = (cfg.start+slot)%(r.x*r.y*r.z);
    let ijk = vec3<u32>(k%r.x,(k/r.x)%r.y,k/(r.x*r.y));
    let fraction = select(vec3<f32>(ijk)/vec3<f32>(max(r-vec3<u32>(1u),vec3<u32>(1u))),
                          vec3<f32>(0.5),r==vec3<u32>(1u));
    let at = cfg.lo + fraction * (cfg.hi - cfg.lo);
    var a = vec4<f32>(0.0);
    var b = vec4<f32>(0.0);
    var c = vec4<f32>(0.0);
    if (slot < cfg.budget) {
        for (var j = lane; j < cfg.rays; j+=64u) {
            let d = dirs[j].xyz;
            let light = path(at,d,j);
            let basis = vec4<f32>(0.2820947918,d.yzx*0.3257350079);
            a += basis*light.r;
            b += basis*light.g;
            c += basis*light.b;
        }
    }
    partial[lane] = SH(a,b,c);
    workgroupBarrier();
    for (var step = 32u; step > 0u; step >>= 1u) {
        if (lane < step) {
            partial[lane].red += partial[lane+step].red;
            partial[lane].green += partial[lane+step].green;
            partial[lane].blue += partial[lane+step].blue;
        }
        workgroupBarrier();
    }
    if (lane==0u && slot<cfg.budget) {
        probes[k] = SH(base[k].red+project(partial[0].red),
                       base[k].green+project(partial[0].green),
                       base[k].blue+project(partial[0].blue));
    }
}
