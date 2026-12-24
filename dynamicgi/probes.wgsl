// Each workgroup integrates one probe. A depth-first tree can be walked
// without per-ray stack memory by jumping to escape on a box miss.
// A point or spot light, or an area light as a point at its centre (see
// trace.go's emitter): direction is a spot's or an area light's front;
// cone x is a spot's 1 / (cos inner - cos outer), y an area light's area
// over pi, z its sides (0 not an area light, 1 one-sided, 2 two-sided,
// 3 and more a tube along direction).
struct Lamp {
    position_range2: vec4<f32>,
    color_intensity: vec4<f32>,
    direction_outer: vec4<f32>,
    cone: vec3<f32>, profile:u32,
};
struct Settings {
    lo: vec3<f32>, start: u32,
    hi: vec3<f32>, budget: u32,
    res: vec3<u32>, rays: u32,
    sun: vec3<f32>, bounces: u32,
    color: vec3<f32>, nodes: u32,
    zenith: vec4<f32>, horizon: vec4<f32>, ground: vec4<f32>,
    skyGain: f32, skySize: u32, visited: u32, sweeps: u32,
    lamps: array<Lamp>,
};
struct SH { red: vec4<f32>, green: vec4<f32>, blue: vec4<f32>, };
struct Hit {
    index: u32, distance: f32, alpha: f32,
    albedo: vec3<f32>, emission: vec3<f32>,
    metal: f32, rough: f32, coat: f32, ior: f32,
};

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
const TWO_SIDED: u32 = 0x40000000u;
const FLAGS: u32 = NO_SHADOW|TWO_SIDED;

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
    // The direct DXIL writer emits invalid bitcode for vector remainders.
    // Wrap each axis separately, including negative half-texel offsets.
    let start = vec2<u32>(vec2<i32>(floor(p)) + vec2<i32>(size));
    let a = vec2<u32>(start.x % size.x, start.y % size.y);
    let b = vec2<u32>((a.x + 1u) % size.x, (a.y + 1u) % size.y);
    let f = fract(p);
    return mix(mix(texel(image,a),texel(image,vec2<u32>(b.x,a.y)),f.x),
               mix(texel(image,vec2<u32>(a.x,b.y)),texel(image,b),f.x),f.y);
}

fn coord(i: u32) -> vec2<f32> {
    return bitcast<vec2<f32>>(vec2<u32>(maps[i],maps[i+1u]));
}

fn shade(t: Triangle, u: f32, v: f32, shadow: bool) -> Hit {
    var h = Hit(MISS,0.0,t.opacity,t.albedo,t.emission,0.0,-1.0,0.0,0.0);
    let m = t.material & ~FLAGS;
    if (m != 0u && (!shadow || t.cutoff != 0.0)) {
        var uv = vec2<f32>(0.0);
        if (t.uv != 0u) {
            uv = (1.0-u-v)*coord(t.uv) + u*coord(t.uv+2u) + v*coord(t.uv+4u);
        }
        let color = sampleMap(maps[m],uv);
        if (t.cutoff != 0.0) { h.alpha *= color.a; }
        if (!shadow) {
            let mr = sampleMap(maps[m+2u],uv);
            h.metal = bitcast<f32>(maps[m+3u])*mr.b;
            h.rough = bitcast<f32>(maps[m+4u]);
            if (h.rough >= 0.0) {
                h.albedo *= color.rgb;
                h.rough *= mr.g;
                h.coat = bitcast<f32>(maps[m+5u]);
                h.ior = bitcast<f32>(maps[m+6u]);
            } else {
                h.albedo *= color.rgb*(1.0-h.metal);
            }
            h.emission *= sampleMap(maps[m+1u],uv).rgb;
        }
    }
    if (t.cutoff>0.0) { h.alpha = select(0.0,1.0,h.alpha>=t.cutoff); }
    h.alpha = min(1.0,h.alpha);
    return h;
}

fn closest(o: vec3<f32>, d: vec3<f32>, near: f32, limit: f32, skip: u32, shadow: bool) -> Hit {
    var hit = Hit(MISS,limit,0.0,vec3<f32>(0.0),vec3<f32>(0.0),0.0,-1.0,0.0,0.0);
    var source = MISS;
    var i = 0u;
    while (i < cfg.nodes) {
        let n = nodes[i];
        if (!intersects(n,o,d,hit.distance)) {
            i = n.escape;
            continue;
        }
        i++;
        for (var k = 0u; k < n.count; k++) {
            let j = n.ids[k];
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
            // Fused cross products can put an axial ray on the shared
            // diagonal just outside both triangles. Allow a few ULPs
            // in barycentric space without sampling outside the face.
            if (u >= -1e-6 && v >= -1e-6 && u+v <= 1.000001 && dist > near && dist < limit &&
                (dist < hit.distance || (dist == hit.distance && t.source < source))) {
                let tu = clamp(u,0.0,1.0);
                let candidate = shade(t,tu,clamp(v,0.0,1.0-tu),shadow);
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

// In the raster passes' units, without 1/pi. See world.direct.
fn direct(accumulated: vec3<f32>, pos: vec3<f32>, n: vec3<f32>, throughput: vec3<f32>, skip: u32) -> vec3<f32> {
    var sum = accumulated;
    if (dot(n,cfg.sun)>0.0 && any(cfg.color>vec3<f32>(0.0))) {
        let tr = visibility(pos,cfg.sun,FAR,skip);
        sum += throughput * cfg.color * (tr * dot(n,cfg.sun));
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
        var lobe = 1.0;
        if (l.cone.z > 0.0) {
            let c = -dot(light,l.direction_outer.xyz);
            lobe = select(max(c,0.0), abs(c), l.cone.z > 1.5);
            if (l.cone.z >= 3.0) { lobe = l.cone.z-3.0 + (4.0-l.cone.z)*sqrt(max(0.0,1.0-c*c)); }
        }
        if (window <= 0.0 || lobe <= 0.0) { continue; }
        let tr = visibility(pos,light,distance,skip);
        if l.cone.z==0.0 {lobe*=beam_gain(l.profile&65535u,l.profile>>16u,-light,l.direction_outer.xyz,l.direction_outer.w);}
        let gain = tr*dot(n,light)*l.color_intensity.w*window*window*lobe/max(1e-4,d2+l.cone.y);
        sum += throughput*l.color_intensity.xyz*gain;
    }
    return sum;
}

struct Continuation {
    diffuse: f32, tint: vec3<f32>, axis: vec3<f32>, rough: f32, transmits: bool,
};

fn mediumIOR(m: u32) -> f32 {
    if (m == 0u) { return 1.0; }
    return bitcast<f32>(maps[m+6u]);
}

fn attenuate(light: vec3<f32>, m: u32, distance: f32) -> vec3<f32> {
    if (m == 0u) { return light; }
    let sigma = bitcast<vec3<f32>>(vec3<u32>(maps[m+7u],maps[m+8u],maps[m+9u]));
    if (all(sigma == vec3<f32>(0.0))) { return light; }
    return light*exp(-distance*sigma);
}

fn fresnel(cosine: f32, f0: f32) -> f32 {
    let x = 1.0-cosine;
    return f0+(1.0-f0)*x*x*x*x*x;
}

// Match surfaceHit.scatter, including the lobe draw and interface winding.
fn scatter(h: Hit, d: vec3<f32>, n: vec3<f32>, incidentIOR: f32, transmittedIOR: f32, seed: u32) -> Continuation {
    let cosine = min(1.0,-dot(n,d));
    let mirror = d+n*(2.0*cosine);
    let white = vec3<f32>(1.0);
    var x = seed*2246822519u+3266489917u;
    x = (x^(x>>16u))*2246822519u;
    let draw = f32(x>>8u)*(1.0/16777216.0);
    let f = fresnel(cosine,0.04);
    let coat = h.coat*f;
    if (h.ior != 0.0) {
        let eta = incidentIOR/transmittedIOR;
        let k = 1.0-eta*eta*(1.0-cosine*cosine);
        let r = (transmittedIOR-incidentIOR)/(transmittedIOR+incidentIOR);
        let glass = select(fresnel(cosine,r*r),0.0,incidentIOR==transmittedIOR);
        if (k<0.0 || draw<coat+(1.0-coat)*glass) {
            return Continuation(0.0,white,mirror,h.rough,false);
        }
        let refracted = d*eta+n*(eta*cosine-sqrt(k));
        return Continuation(0.0,h.albedo,refracted,h.rough,true);
    }
    let diffuse = (1.0-coat)*(1.0-h.metal)*(1.0-f);
    if (draw < coat) { return Continuation(diffuse,white,mirror,0.0,false); }
    if (draw < coat+(1.0-coat)*h.metal) { return Continuation(diffuse,h.albedo,mirror,h.rough,false); }
    if (draw < 1.0-diffuse) { return Continuation(diffuse,white,mirror,h.rough,false); }
    return Continuation(diffuse,h.albedo,vec3<f32>(0.0),0.0,false);
}

// Level zero of the optional RGBA16F environment cube follows the material
// table. Use incident radiance here, before integrating the SH projection.
fn skyTexel(baseOffset: u32, x: u32, y: u32) -> vec3<f32> {
    let at = baseOffset+2u*(x+y*cfg.skySize);
    return max(vec3<f32>(0.0),vec3<f32>(unpack2x16float(maps[at]), unpack2x16float(maps[at+1u]).x));
}

fn escapedLight(d: vec3<f32>) -> vec3<f32> {
    if (cfg.skySize==0u) {
        if (d.y>=0.0) { return mix(cfg.horizon.rgb,cfg.zenith.rgb,sqrt(d.y)); }
        return mix(cfg.horizon.rgb,cfg.ground.rgb,sqrt(min(-4.0*d.y,1.0)));
    }
    let major = max(abs(d.x),max(abs(d.y),abs(d.z)));
    var face = 0u;
    var uv = vec2<f32>(-d.z,-d.y);
    if (major==abs(d.x)) {
        if (d.x<0.0) { face=1u; uv.x=d.z; }
    } else if (major==abs(d.y)) {
        face=2u;
        uv=d.xz;
        if (d.y<0.0) { face=3u; uv.y=-d.z; }
    } else {
        face=4u;
        uv.x=d.x;
        if (d.z<0.0) { face=5u; uv.x=-d.x; }
    }
    let n = cfg.skySize;
    let offset = arrayLength(&maps)-(6u-face)*n*n*2u;
    let coord = clamp((uv/major*0.5+0.5)*f32(n)-0.5,vec2<f32>(0.0),vec2<f32>(f32(n-1u)));
    let lo = vec2<u32>(coord);
    let hi = min(lo+vec2<u32>(1u),vec2<u32>(n-1u));
    let f = fract(coord);
    return mix(mix(skyTexel(offset,lo.x,lo.y),skyTexel(offset,hi.x,lo.y),f.x),
               mix(skyTexel(offset,lo.x,hi.y),skyTexel(offset,hi.x,hi.y),f.x),f.y);
}

// Where a ray from inside a solid leaves the last of the shells around it.
fn surface_exit(o: vec3<f32>, d: vec3<f32>) -> f32 {
    var near = 1e-5;
    for (var layer=0u; layer<MAX_LAYERS; layer++) {
        let h = closest(o,d,near,FAR,MISS,false);
        if (h.index==MISS) { break; }
        let t = triangles[h.index];
        if (dot(cross(t.e1,t.e2),d)<=0.0) { break; }
        near = h.distance;
    }
    return near;
}

// A filtered probe numbers its rays across all its sweeps. The number
// picks each segment's direction from additive sequences (Roberts 2018, R2,
// then square roots of primes), so the sweeps together cover the sphere as
// evenly as one large set. Random turns would leave patches of light on
// the walls. Each probe shifts the sequences by its own amount.
var<private> ray_number: u32;
var<private> ray_shift: u32;

fn scramble(v: u32) -> u32 {
    var x = v*2654435769u+1013904223u;
    x = (x^(x>>16u))*2246822519u;
    x = (x^(x>>13u))*3266489917u;
    return x^(x>>16u);
}

fn sequence_dir(depth: u32) -> vec3<f32> {
    // Fractional parts in units of 2^-32.
    var step = vec2<u32>(3242174889u,2447445414u);
    if (depth==1u) { step = vec2<u32>(1779033703u,3144134277u); }
    if (depth==2u) { step = vec2<u32>(1013904242u,2773480762u); }
    if (depth>2u) { step = vec2<u32>(1359893119u,2600822924u); }
    let shift = vec2<u32>(scramble(ray_shift*16u+2u*depth),scramble(ray_shift*16u+2u*depth+1u));
    let q = vec2<f32>((ray_number*step+shift)>>vec2<u32>(8u))*(1.0/16777216.0);
    let y = 1.0-2.0*q.x;
    let ring = sqrt(max(0.0,1.0-y*y));
    let turn = 2.0*PI*q.y;
    return vec3<f32>(ring*cos(turn),y,ring*sin(turn));
}

// The first ray segment starts start metres along dir.
fn path(origin: vec3<f32>, dir: vec3<f32>, index: u32, start: f32) -> vec3<f32> {
    var o = origin;
    var d = dir;
    var skip = MISS;
    var seed = index;
    var sum = vec3<f32>(0.0);
    var throughput = vec3<f32>(1.0);
    // Entry zero is air. Each hit can enter at most one more medium.
    var media: array<u32,9>;
    var level = 0u;
    for (var depth = 0u; depth < cfg.bounces; depth++) {
        let current = media[level];
        var nextLevel = level;
        var near = select(1e-5,start,depth==0u);
        var remaining = 1.0;
        let choice = f32((seed*2654435769u+1013904223u)>>8u)*(1.0/16777216.0);
        var next = vec3<f32>(0.0);
        var pos = vec3<f32>(0.0);
        var n = vec3<f32>(0.0);
        var selected = MISS;
        var continuation: Continuation;
        for (var layer=0u; layer<MAX_LAYERS; layer++) {
            let h = closest(o,d,near,FAR,skip,false);
            if (h.index == MISS) {
                if (cfg.skyGain>0.0) {
                    sum += throughput*escapedLight(d)*(remaining*cfg.skyGain);
                }
                break;
            }
            let t = triangles[h.index];
            let at = o+d*h.distance;
            var normal = normalize(cross(t.e1,t.e2));
            let exiting = dot(normal,d)>0.0;
            if (exiting) { normal = -normal; }
            var sampled = Continuation(1.0,h.albedo,vec3<f32>(0.0),0.0,false);
            var medium = current;
            var destination = h.ior;
            if (h.ior!=0.0 && exiting) {
                if (level==0u) { medium=t.material & ~FLAGS; }
                destination = mediumIOR(media[max(1u,level)-1u]);
            }
            if (h.rough>=0.0) { sampled = scatter(h,d,normal,mediumIOR(medium),destination,seed); }
            let incident = attenuate(throughput,medium,h.distance);
            let reflected = incident*h.albedo*sampled.diffuse;
            let weight = remaining*h.alpha;
            sum += incident*h.emission*weight;
            if (any(reflected!=vec3<f32>(0.0))) {sum = direct(sum,at,normal,reflected*weight,h.index);}
            remaining *= 1.0-h.alpha;
            if (selected==MISS && choice>=remaining) {
                selected = h.index;
                continuation = sampled;
                next = incident*sampled.tint;
                if (h.ior!=0.0) {
                    if (exiting && sampled.transmits) {
                        nextLevel = max(1u,level)-1u;
                    } else if ((!exiting && sampled.transmits) || (exiting && level==0u && !sampled.transmits)) {
                        nextLevel++;
                        media[nextLevel] = t.material & ~FLAGS;
                    }
                }
                pos = at;
                n = normal;
            }
            if (remaining==0.0) { break; }
            near = h.distance;
        }
        if (selected==MISS || all(next==vec3<f32>(0.0)) || depth+1u == cfg.bounces) { break; }
        throughput = next;
        level = nextLevel;
        seed = seed*1664525u+1013904223u;
        if (dot(continuation.axis,n)<0.0) { n = -n; }
        var bounce = n;
        if (ray_shift!=0u) { bounce += sequence_dir(depth+1u); }
        else { bounce += dirs[(seed>>8u)%cfg.rays].xyz; }
        if (any(continuation.axis!=vec3<f32>(0.0))) {
            let r = continuation.rough*continuation.rough;
            bounce = continuation.axis*(1.0-r)+bounce*r;
        }
        if (dot(bounce,bounce)<1e-10) {break;}
        o = pos;
        d = normalize(bounce);
        skip = selected;
    }
    return sum;
}

// Probe all 26 adjacent cell directions and 24 intermediate angles.
// Each workgroup shares the candidate planes before confirmation.
var<workgroup> reach: array<f32,6>;
// How axial rays first meet a surface: 0 from in front, 1 from behind, 8
// from behind and inside the grid. A node with all six from behind is in a
// solid, or in a room drawn as a shell. The shell lies outside the grid or
// is two-sided, as nothing could be seen in it otherwise.
var<workgroup> behind: array<u32,6>;
const SUPPORT_RAYS: u32 = 50u;
var<workgroup> planes: array<vec4<f32>,50>;

// Whether a ray that enters a surface at start comes out into the open
// within the reach of a cell. If not, no probe the cell could use lies
// behind the surface, so its plane need not hide anything. An endless plane
// there would only cut off points beside a ball or in front of a step. A
// sheet, which has no far side of its own, always counts as open.
fn opens_behind(o: vec3<f32>, axis: vec3<f32>, start: f32, limit: f32) -> bool {
    var near = start;
    for (var layer=0u; layer<4u; layer++) {
        let far = closest(o,axis,near+1e-4,FAR,MISS,true);
        if (far.index==MISS) { return true; }
        let t = triangles[far.index];
        if ((t.material & TWO_SIDED)!=0u || dot(cross(t.e1,t.e2),axis)<=0.0) { return true; }
        if (far.distance>limit) { return false; }
        let at = o+axis*far.distance;
        if (any(((at<cfg.lo) | (at>cfg.hi)) & (cfg.res>vec3<u32>(1u)))) { return false; }
        // Solids that touch count as one.
        let next = closest(o,axis,far.distance-1e-3,far.distance+1e-3,far.index,true);
        if (next.index==MISS) { return true; }
        let u = triangles[next.index];
        if (dot(cross(u.e1,u.e2),axis)>=0.0) { return true; }
        near = far.distance+1e-3;
    }
    return true;
}
fn support(o: vec3<f32>, lane: u32, radius: f32) {
    var axis = vec3<f32>(0.0);
    if (lane<6u) {
        axis[lane%3u] = select(1.0,-1.0,lane>=3u);
        reach[lane] = FAR;
        behind[lane] = 0u;
    } else if (lane<14u) {
        let bits = vec3<u32>(lane-6u) & vec3<u32>(1u,2u,4u);
        axis = select(vec3<f32>(-0.57735027),vec3<f32>(0.57735027),bits!=vec3<u32>(0u));
    } else if (lane<26u) {
        let edge = lane-14u;
        let plane = edge/4u;
        axis[plane] = select(-0.70710678,0.70710678,(edge&1u)!=0u);
        axis[(plane+1u)%3u] = select(-0.70710678,0.70710678,(edge&2u)!=0u);
    } else {
        // Two additional slopes between each pair of axial probes catch
        // thin partitions falling between the 45 degree and axial rays.
        let edge = lane-26u;
        let major = edge/8u;
        let minor = (major+1u+((edge>>2u)&1u))%3u;
        axis[major] = select(-0.89442719,0.89442719,(edge&1u)!=0u);
        axis[minor] = select(-0.4472136,0.4472136,(edge&2u)!=0u);
    }
    planes[lane] = vec4<f32>(0.0);
    var near = 1e-5;
    for (var layer=0u; layer<MAX_LAYERS; layer++) {
        let h = closest(o,axis,near,select(radius,FAR,lane<6u),MISS,true);
        if (h.index==MISS) { break; }
        // Shadow hits sample coverage only. Read the interface IOR
        // directly from the packed specular material.
        let m = triangles[h.index].material & ~FLAGS;
        if (h.alpha>=0.95 && (m==0u || maps[m+6u]==0u)) {
            let tri = triangles[h.index];
            if (lane<6u) {
                reach[lane] = h.distance;
                if ((tri.material & TWO_SIDED)==0u && dot(cross(tri.e1.xyz,tri.e2.xyz),axis)>0.0) {
                    let at = o+axis*h.distance;
                    behind[lane] = select(1u,8u,all(at>=cfg.lo) && all(at<=cfg.hi));
                }
            }
            if (h.distance>radius) { break; }
            if (dot(cross(tri.e1.xyz,tri.e2.xyz),axis)<0.0 && (tri.material & TWO_SIDED)==0u
                && !opens_behind(o,axis,h.distance,radius)) { break; }
            var n = normalize(cross(tri.e1.xyz,tri.e2.xyz));
            if (dot(n,axis)<0.0) { n = -n; }
            planes[lane] = vec4<f32>(n,h.distance*dot(n,axis));
            break;
        }
        near = h.distance;
    }
}

// Keep the visibility records at the grid node, but give radiance rays
// clearance when the node almost touches a surface. Choose one of the six
// measured segments so a corner cannot push the origin through a diagonal
// wall. Stop well short of the opposing wall in narrow gaps.
fn radiance_origin(at: vec3<f32>, cell: vec3<f32>) -> vec3<f32> {
    var shift = vec3<f32>(0.0);
    var best = 0.0;
    for (var i=0u; i<3u; i++) {
        let front = reach[i];
        let back = reach[i+3u];
        let clear = min(cell[i]*0.08, 0.08);
        let distance = min(clear-min(front,back), max(front,back)*0.25);
        if (distance>best && abs(front-back)>clear) {
            best = distance;
            shift = vec3<f32>(0.0);
            shift[i] = select(-distance,distance,front>back);
        }
    }
    return at+shift;
}

// Store the octahedral normal and the distance as three ten-bit values.
// Bias the bit pattern into the normal finite f32 range. Zero stays empty.
fn packPlane(wall: vec4<f32>, radius: f32) -> f32 {
    if (wall.w==0.0) { return 0.0; }
    let n = wall.xyz;
    var e = n.xy/(abs(n.x)+abs(n.y)+abs(n.z));
    if (n.z<0.0) {
        e = (1.0-abs(e.yx))*select(vec2<f32>(-1.0),vec2<f32>(1.0),e>=vec2<f32>(0.0));
    }
    let values = vec3<f32>(e*0.5+0.5,wall.w/radius);
    let q = vec3<u32>(round(clamp(values,vec3<f32>(0.0),vec3<f32>(1.0))*1023.0));
    return bitcast<f32>(0x00800000u+(q.x|(q.y<<10u)|(q.z<<20u)));
}

fn samePlane(a: vec4<f32>, b: vec4<f32>) -> bool {
    return dot(a.xyz,b.xyz)>0.99999 && abs(a.w-b.w)<0.0001*max(1.0,a.w);
}

// A single triangle on a prop should not darken an entire probe cell.
// Confirm each candidate in its own lane, retaining the first match.
fn confirmedPlane(lane: u32) -> bool {
    let a = planes[lane];
    if (a.w==0.0) { return false; }
    // Keep an off-axis partition even if its normal is axial. Only discard
    // the plane when the corresponding centre ray already blocks it.
    for (var k=0u; k<3u; k++) {
        if (abs(a[k])>=0.9999) {
            let side = select(k,k+3u,a[k]<0.0);
            if (reach[side]<=a.w+0.0001*max(1.0,a.w)) { return false; }
        }
    }
    for (var i=0u;i<SUPPORT_RAYS;i++) {
        if (i!=lane && samePlane(a,planes[i])) { return i>lane; }
    }
    return false;
}

// Keep the four closest confirmed blockers in the existing history word.
fn blockerPlanes(radius: f32) -> vec4<f32> {
    var nearest: array<vec4<f32>,4>;
    for (var i=0u;i<SUPPORT_RAYS;i++) {
        var candidate = planes[i];
        if (candidate.w==0.0) { continue; }
        for (var j=0u;j<4u;j++) {
            let old = nearest[j];
            if (old.w==0.0 || candidate.w<old.w) {
                nearest[j] = candidate;
                candidate = old;
                if (candidate.w==0.0) { break; }
            }
        }
    }
    return vec4<f32>(packPlane(nearest[0],radius),packPlane(nearest[1],radius),
                     packPlane(nearest[2],radius),packPlane(nearest[3],radius));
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
    let count = r.x*r.y*r.z;
    let filtered = arrayLength(&probes)>count;
    let cursor = (cfg.start+slot)%count;
    var k = cursor;
    if (filtered) {
        let ids = dirs[cfg.rays+cursor/4u];
        k = u32(ids[cursor%4u]);
    }
    let ijk = vec3<u32>(k%r.x,(k/r.x)%r.y,k/(r.x*r.y));
    let fraction = select(vec3<f32>(ijk)/vec3<f32>(max(r-vec3<u32>(1u),vec3<u32>(1u))),
                          vec3<f32>(0.5),r==vec3<u32>(1u));
    let at = cfg.lo + fraction * (cfg.hi - cfg.lo);
    var a = vec4<f32>(0.0);
    var b = vec4<f32>(0.0);
    var c = vec4<f32>(0.0);
    let cell = (cfg.hi-cfg.lo)/vec3<f32>(max(r-vec3<u32>(1u),vec3<u32>(1u)));
    let radius = length(cell);
    // The queue is a permutation until the next edit. A dispatch may
    // straddle a sweep boundary even when the budget is smaller than count.
    let phase = (cfg.visited+slot)/count;
    if (filtered && slot<cfg.budget) {
        if (lane<SUPPORT_RAYS) { support(at,lane,radius); }
    }
    workgroupBarrier();
    var origin = at;
    var buried = false;
    var compact = false;
    if (filtered && slot<cfg.budget) {
        // All six from behind, at least three of them inside the grid.
        let sum = behind[0]+behind[1]+behind[2]+behind[3]+behind[4]+behind[5];
        buried = sum/8u+sum%8u==6u && sum>=24u;
        // Light on the surface of an object about as deep as it is wide is
        // close to that at its middle. Not so for a wall between two rooms.
        let across = vec3<f32>(reach[0]+reach[3],reach[1]+reach[4],reach[2]+reach[5]);
        compact = buried && sum==48u
               && max(across.x,max(across.y,across.z))<3.0*min(across.x,min(across.y,across.z));
        if (!buried) { origin = radiance_origin(at,cell); }
    }
    let testingPlane = filtered && slot<cfg.budget && lane<SUPPORT_RAYS;
    var confirmed = false;
    if (testingPlane) { confirmed = confirmedPlane(lane); }
    workgroupBarrier();
    if (testingPlane && !confirmed) { planes[lane] = vec4<f32>(0.0); }
    if (slot < cfg.budget) {
        for (var j = lane; j < cfg.rays; j+=64u) {
            var d = dirs[j].xyz;
            var seed = j;
            if (filtered) {
                // Rays come in opposite pairs. In a uniform field their
                // first moments cancel.
                ray_number = (j+phase*cfg.rays)/2u;
                ray_shift = k+1u;
                d = sequence_dir(0u);
                if (((j+phase*cfg.rays)&1u)!=0u) { d = -d; }
                seed += 1664525u*(k+phase*count);
            }
            // A buried node gathers the light around its solid, which
            // stands in where every other probe is hidden.
            var start = 1e-5;
            if (buried) { start = surface_exit(origin,d); }
            let light = path(origin,d,seed,start);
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
        var result = SH(base[k].red+project(partial[0].red),
                       base[k].green+project(partial[0].green),
                       base[k].blue+project(partial[0].blue));
        if (filtered) {
            let pos = vec3<f32>(reach[0],reach[1],reach[2]);
            let neg = vec3<f32>(reach[3],reach[4],reach[5]);
            let walls = blockerPlanes(radius);
            // A new scene starts with a fresh sample. Within that scene
            // every sample counts, even a lone hit on a small bright lamp.
            let samples = f32(phase+1u);
            if (phase>0u) {
                let old = probes[k];
                result.red = mix(old.red,result.red,1.0/samples);
                result.green = mix(old.green,result.green,1.0/samples);
                result.blue = mix(old.blue,result.blue,1.0/samples);
            }
            probes[k+count] = SH(vec4<f32>(pos,samples+select(0.0,select(0.4,0.6,compact),buried)),vec4<f32>(neg,f32((phase+1u)%cfg.sweeps)),walls);
        }
        probes[k] = result;
    }
}
