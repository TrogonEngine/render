// Cloth by position-based dynamics with compliance and small steps (Macklin
// and others, "Small Steps in Physics Simulation", 2019). cloth_solver.go
// does the same on the processor: keep the two in step.
struct ClothCollider {
    at: vec4<f32>,       // centre at the last frame, radius
    turn: vec4<f32>,     // quaternion
    at_now: vec4<f32>,   // the same at this frame
    turn_now: vec4<f32>,
    half: vec4<f32>,     // half size of the box that the radius rounds, friction
}
struct ClothHold {
    rows: array<vec4<f32>,3>,     // from the mesh to the cloth's space, last frame
    rows_now: array<vec4<f32>,3>, // and this one
}
struct ClothParams {
    counts: vec4<u32>,   // particles, render vertices, colliders, hash cells
    offsets: vec4<u32>,  // of neighbours, threads, vertices and bends in the topology
    gravity: vec4<f32>,  // speed gained in a step, seconds of a step
    wind: vec4<f32>,     // metres per second, seconds of a tick
    air: vec4<f32>,      // drag across and along the sheet per metre, gust, damping of a step
    phase: vec4<f32>,    // of the three waves in the wind
    phase_now: vec4<f32>,
    anchor: vec4<f32>,   // origin of the drawn mesh, share of a tick to look ahead
    contact: vec4<f32>,  // thickness, distance between folds, greatest move in a step, steps in a tick
    holds: array<ClothHold,32>,
    colliders: array<ClothCollider,32>,
}
struct ClothStep {
    first: u32,          // constraints
    count: u32,
    from_time: f32,      // of the time between two frames
    to_time: f32,
}
@group(0) @binding(0) var<uniform> cloth: ClothParams;
@group(0) @binding(1) var<uniform> cloth_step: ClothStep;
// Four runs of a vector for each particle: position and inverse mass, the
// position before the step, velocity, and the push of the air in one step.
// A fifth holds the position before the tick, a sixth the push between folds.
@group(0) @binding(2) var<storage,read_write> cloth_state: array<vec4<f32>>;
@group(0) @binding(3) var<storage,read> cloth_topology: array<u32>;
@group(0) @binding(4) var<storage,read_write> cloth_mesh: array<f32>;
@group(0) @binding(5) var<storage,read_write> cloth_cells: array<atomic<u32>>;

const CLOTH_PARTICLE = 10u;
const CLOTH_CELL = 7u; // a count and six particles
const CLOTH_SLACK = 400.0; // as clothSlack
const NONE = 0xffffffffu;

fn topo(i: u32) -> f32 { return bitcast<f32>(cloth_topology[i]); }
fn rest_of(i: u32) -> vec3<f32> {
    let k = i*CLOTH_PARTICLE;
    return vec3<f32>(topo(k),topo(k+1u),topo(k+2u));
}
fn hold_of(i: u32) -> u32 { return cloth_topology[i*CLOTH_PARTICLE+6u]; }

fn held(i: u32, hold: u32, t: f32) -> vec3<f32> {
    let p = vec4<f32>(rest_of(i),1.0);
    let h = &cloth.holds[hold];
    let a = vec3<f32>(dot((*h).rows[0],p),dot((*h).rows[1],p),dot((*h).rows[2],p));
    let b = vec3<f32>(dot((*h).rows_now[0],p),dot((*h).rows_now[1],p),dot((*h).rows_now[2],p));
    return mix(a,b,t);
}

// The air moves with the wind and carries three waves of eddies with it.
fn air_at(p: vec3<f32>, t: f32) -> vec3<f32> {
    let phase = mix(cloth.phase,cloth.phase_now,t);
    let a = sin(dot(p,vec3<f32>(1.3,0.7,1.1))-phase.x);
    let b = sin(dot(p,vec3<f32>(-2.9,2.3,3.7))-phase.y);
    let c = sin(dot(p,vec3<f32>(7.1,5.3,-6.1))-phase.z);
    let w = cloth.wind.xyz;
    let side = cross(w,vec3<f32>(0.0,1.0,0.0));
    let gust = cloth.air.z;
    return w*(1.0+gust*(0.55*a+0.3*b)) + side*(0.1+0.45*gust)*(0.5*b+0.35*c+0.3*a)
        + vec3<f32>(0.0,length(w)*(0.06+0.25*gust)*(0.6*c+0.4*b),0.0);
}

@compute @workgroup_size(64)
fn cs_cloth_air(@builtin(global_invocation_id) id: vec3<u32>) {
    let n = cloth.counts.x;
    let i = id.x;
    if (i >= n) { return; }
    let p = cloth_state[i];
    cloth_state[4u*n+i] = p;
    let k = i*CLOTH_PARTICLE;
    let first = cloth.offsets.x + 2u*cloth_topology[k+4u];
    var normal = vec3<f32>(0.0);
    for (var j=0u; j<cloth_topology[k+5u]; j++) {
        let b = cloth_state[cloth_topology[first+2u*j]].xyz;
        let c = cloth_state[cloth_topology[first+2u*j+1u]].xyz;
        normal += cross(b-p.xyz,c-p.xyz);
    }
    let l = dot(normal,normal);
    normal = select(vec3<f32>(0.0),normal*inverseSqrt(max(l,1e-30)),l > 1e-30);
    // The drag slows the sheet towards the wind and can not pass it, however
    // light the sheet is.
    let rel = air_at(p.xyz,cloth_step.to_time)-cloth_state[2u*n+i].xyz;
    let across = dot(rel,normal);
    let along = rel-normal*across;
    let dt = cloth.wind.w;
    let push = normal*across*(1.0-exp(-cloth.air.x*abs(across)*dt)) + along*(1.0-exp(-cloth.air.y*length(rel)*dt));
    cloth_state[3u*n+i] = vec4<f32>(push/cloth.contact.w,0.0);
}

@compute @workgroup_size(64)
fn cs_cloth_predict(@builtin(global_invocation_id) id: vec3<u32>) {
    let n = cloth.counts.x;
    let i = id.x;
    if (i >= n) { return; }
    let p = cloth_state[i];
    let hold = hold_of(i);
    cloth_state[n+i] = p;
    if (hold != NONE) {
        cloth_state[i] = vec4<f32>(held(i,hold,cloth_step.to_time),0.0);
        return;
    }
    let h = cloth.gravity.w;
    let v = (cloth_state[2u*n+i].xyz + cloth.gravity.xyz + cloth_state[3u*n+i].xyz)*cloth.air.w;
    var move = v*h;
    let l = length(move);
    move *= min(1.0,cloth.contact.z/max(l,1e-20));
    cloth_state[i] = vec4<f32>(p.xyz+move,p.w);
}

// No two constraints of one run share a particle.
@compute @workgroup_size(64)
fn cs_cloth_solve(@builtin(global_invocation_id) id: vec3<u32>) {
    if (id.x >= cloth_step.count) { return; }
    let k = cloth.offsets.y + 4u*(cloth_step.first+id.x);
    let i = cloth_topology[k];
    let j = cloth_topology[k+1u];
    let a = cloth_state[i];
    let b = cloth_state[j];
    let d = b.xyz-a.xyz;
    let l = length(d);
    let w = a.w+b.w;
    if (l < 1e-9 || w == 0.0) { return; }
    let rest = topo(k+2u);
    let soft = topo(k+3u)*select(1.0,CLOTH_SLACK,l < rest);
    let s = (l-rest)/((w+soft)*l);
    cloth_state[i] = vec4<f32>(a.xyz+d*(s*a.w),a.w);
    cloth_state[j] = vec4<f32>(b.xyz-d*(s*b.w),b.w);
}

@compute @workgroup_size(64)
fn cs_cloth_bend(@builtin(global_invocation_id) id: vec3<u32>) {
    if (id.x >= cloth_step.count) { return; }
    let k = cloth.offsets.w + 10u*(cloth_step.first+id.x);
    var p: array<vec4<f32>,4>;
    var sum = vec3<f32>(0.0);
    var w = 0.0;
    for (var i=0u; i<4u; i++) {
        p[i] = cloth_state[cloth_topology[k+i]];
        let c = topo(k+4u+i);
        sum += p[i].xyz*c;
        w += p[i].w*c*c;
    }
    let l = length(sum);
    if (l < 1e-9) { return; }
    sum *= (l-topo(k+8u))/((w+topo(k+9u))*l);
    for (var i=0u; i<4u; i++) {
        cloth_state[cloth_topology[k+i]] = vec4<f32>(p[i].xyz-sum*(p[i].w*topo(k+4u+i)),p[i].w);
    }
}

fn turned(q: vec4<f32>, v: vec3<f32>) -> vec3<f32> {
    let t = 2.0*cross(q.xyz,v);
    return v+q.w*t+cross(q.xyz,t);
}

@compute @workgroup_size(64)
fn cs_cloth_finish(@builtin(global_invocation_id) id: vec3<u32>) {
    let n = cloth.counts.x;
    let i = id.x;
    if (i >= n) { return; }
    let state = cloth_state[i];
    let prior = cloth_state[n+i].xyz;
    var p = state.xyz;
    if (state.w > 0.0) {
        // The way to the nearest pin along the sheet is a hard limit, which
        // stops a coarse or heavy sheet from stretching (Kim and others,
        // "Long Range Attachments", 2012).
        let k = i*CLOTH_PARTICLE;
        let pin = cloth_topology[k+7u];
        if (pin != NONE) {
            let o = cloth_state[pin].xyz;
            let d = p-o;
            p = o+d*min(1.0,topo(k+8u)/max(length(d),1e-20));
        }
        for (var c=0u; c<cloth.counts.z; c++) {
            let shape = &cloth.colliders[c];
            let reach = (*shape).at.w+cloth.contact.x;
            let at = mix((*shape).at.xyz,(*shape).at_now.xyz,cloth_step.to_time);
            let turn = normalize(mix((*shape).turn,(*shape).turn_now,cloth_step.to_time));
            let back = vec4<f32>(-turn.xyz,turn.w);
            let q = turned(back,p-at);
            let half = (*shape).half.xyz;
            let core = clamp(q,-half,half);
            var out = q-core;
            var depth = 0.0;
            let l = dot(out,out);
            if (l > 0.0) {
                if (l >= reach*reach) { continue; }
                let d = sqrt(l);
                out /= d;
                depth = reach-d;
            } else {
                // Inside the box: leave by the nearest side.
                let gap = half-abs(q);
                let least = min(gap.x,min(gap.y,gap.z));
                let side = select(vec3<f32>(-1.0),vec3<f32>(1.0),q >= vec3<f32>(0.0));
                if (gap.x == least) { out = vec3<f32>(side.x,0.0,0.0); }
                else if (gap.y == least) { out = vec3<f32>(0.0,side.y,0.0); }
                else { out = vec3<f32>(0.0,0.0,side.z); }
                depth = least+reach;
            }
            let normal = turned(turn,out);
            p += normal*depth;
            // Friction holds the point to the surface as it moves.
            let from_at = mix((*shape).at.xyz,(*shape).at_now.xyz,cloth_step.from_time);
            let from_turn = normalize(mix((*shape).turn,(*shape).turn_now,cloth_step.from_time));
            var slip = p-prior-(at+turned(turn,q)-from_at-turned(from_turn,q));
            slip -= normal*dot(slip,normal);
            p -= slip*min(1.0,(*shape).half.w*depth/max(length(slip),1e-20));
        }
        cloth_state[i] = vec4<f32>(p,state.w);
    }
    cloth_state[2u*n+i] = vec4<f32>((p-prior)/cloth.gravity.w,0.0);
}

fn cell_of(p: vec3<f32>) -> vec3<i32> { return vec3<i32>(floor(p/cloth.contact.y)); }
fn slot_of(c: vec3<i32>) -> u32 {
    let u = vec3<u32>(c);
    return (((u.x*73856093u) ^ (u.y*19349663u) ^ (u.z*83492791u)) & (cloth.counts.w-1u))*CLOTH_CELL;
}

@compute @workgroup_size(64)
fn cs_cloth_empty(@builtin(global_invocation_id) id: vec3<u32>) {
    if (id.x >= cloth.counts.w) { return; }
    atomicStore(&cloth_cells[id.x*CLOTH_CELL],0u);
}

@compute @workgroup_size(64)
fn cs_cloth_sort(@builtin(global_invocation_id) id: vec3<u32>) {
    if (id.x >= cloth.counts.x) { return; }
    let k = slot_of(cell_of(cloth_state[id.x].xyz));
    let place = atomicAdd(&cloth_cells[k],1u);
    if (place+1u < CLOTH_CELL) { atomicStore(&cloth_cells[k+1u+place],id.x); }
}

// Particles of two folds keep apart like balls. Neighbours in the sheet may
// be as close as they are at rest.
@compute @workgroup_size(64)
fn cs_cloth_part(@builtin(global_invocation_id) id: vec3<u32>) {
    let n = cloth.counts.x;
    let i = id.x;
    if (i >= n) { return; }
    let a = cloth_state[i];
    let moved = a.xyz-cloth_state[n+i].xyz;
    let rest = rest_of(i);
    let cell = cell_of(a.xyz);
    var sum = vec3<f32>(0.0);
    var hits = 0.0;
    if (a.w > 0.0) {
        for (var c=0; c<27; c++) {
            let near = cell+vec3<i32>(c%3,(c/3)%3,c/9)-vec3<i32>(1);
            let k = slot_of(near);
            let count = min(atomicLoad(&cloth_cells[k]),CLOTH_CELL-1u);
            for (var e=0u; e<count; e++) {
                let j = atomicLoad(&cloth_cells[k+1u+e]);
                if (j == i) { continue; }
                let b = cloth_state[j];
                if (any(cell_of(b.xyz) != near)) { continue; } // another cell of the same slot
                let d = a.xyz-b.xyz;
                let l = length(d);
                if (l >= cloth.contact.y || l < 1e-9) { continue; }
                let gap = min(cloth.contact.y,distance(rest,rest_of(j)))-l;
                if (gap <= 0.0) { continue; }
                let share = a.w/(a.w+b.w);
                let normal = d/l;
                var slip = moved-(b.xyz-cloth_state[n+j].xyz);
                slip -= normal*dot(slip,normal);
                sum += share*(normal*gap-slip*min(0.5,0.3*gap/max(length(slip),1e-20)));
                hits += 1.0;
            }
        }
    }
    cloth_state[5u*n+i] = vec4<f32>(sum/max(1.0,hits),0.0);
}

@compute @workgroup_size(64)
fn cs_cloth_apart(@builtin(global_invocation_id) id: vec3<u32>) {
    let n = cloth.counts.x;
    if (id.x >= n) { return; }
    cloth_state[id.x] += cloth_state[5u*n+id.x];
}

// Pins are drawn where they are now, and the rest where it is heading, so
// that nothing trails behind the frame.
fn shown(i: u32) -> vec3<f32> {
    let hold = hold_of(i);
    if (hold != NONE) { return held(i,hold,1.0)-cloth.anchor.xyz; }
    let p = cloth_state[i].xyz;
    return p+(p-cloth_state[4u*cloth.counts.x+i].xyz)*cloth.anchor.w-cloth.anchor.xyz;
}

@compute @workgroup_size(64)
fn cs_cloth_shape(@builtin(global_invocation_id) id: vec3<u32>) {
    if (id.x >= cloth.counts.y) { return; }
    let v = cloth.offsets.z+6u*id.x;
    let i = cloth_topology[v];
    let p = shown(i);
    let k = i*CLOTH_PARTICLE;
    let first = cloth.offsets.x + 2u*cloth_topology[k+4u];
    var normal = vec3<f32>(0.0);
    for (var j=0u; j<cloth_topology[k+5u]; j++) {
        normal += cross(shown(cloth_topology[first+2u*j])-p,shown(cloth_topology[first+2u*j+1u])-p);
    }
    let l = dot(normal,normal);
    normal = select(vec3<f32>(0.0,1.0,0.0),normal*inverseSqrt(max(l,1e-30)),l > 1e-30);
    var tangent = topo(v+3u)*(shown(cloth_topology[v+1u])-p)+topo(v+4u)*(shown(cloth_topology[v+2u])-p);
    tangent -= normal*dot(normal,tangent);
    let s = dot(tangent,tangent);
    if (s > 1e-20) {
        tangent *= inverseSqrt(s);
    } else {
        tangent = normalize(cross(normal,select(vec3<f32>(1.0,0.0,0.0),vec3<f32>(0.0,0.0,1.0),abs(normal.x) > 0.7)));
    }
    let o = 12u*id.x;
    cloth_mesh[o] = p.x;
    cloth_mesh[o+1u] = p.y;
    cloth_mesh[o+2u] = p.z;
    cloth_mesh[o+3u] = normal.x;
    cloth_mesh[o+4u] = normal.y;
    cloth_mesh[o+5u] = normal.z;
    cloth_mesh[o+8u] = tangent.x;
    cloth_mesh[o+9u] = tangent.y;
    cloth_mesh[o+10u] = tangent.z;
    cloth_mesh[o+11u] = topo(v+5u);
}
