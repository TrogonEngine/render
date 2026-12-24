// Plants that something pushes aside (grass.go). bend_field holds the way
// they lean along X and Z, 1 when flat, now and in the last frame. It wraps
// around, so it moves with the camera without a copy.
fn grass_at(world: vec2<f32>, corner: vec2<f32>) -> vec4<f32> {
    let side = frame.grass_info.z;
    let q = (world-corner)*frame.grass_area.z;
    if (any(q < vec2<f32>(0.0)) || any(q >= vec2<f32>(f32(side-1u)))) { return vec4<f32>(0.0); }
    let first = vec2<u32>(q);
    let f = q-vec2<f32>(first);
    var sum = vec4<f32>(0.0);
    for (var i = 0u; i < 4u; i++) {
        let step = vec2<u32>(i&1u,i>>1u);
        let w = select(1.0-f,f,step == vec2<u32>(1u));
        let at = (first+step+frame.grass_info.xy)&vec2<u32>(side-1u);
        sum += textureLoad(bend_field,vec2<i32>(at),0)*(w.x*w.y);
    }
    return sum;
}

// A blade bends into an arc and keeps its length. It never goes far beyond
// the ground, so a long one lies down from where it is level.
fn grass_lean(lean: vec2<f32>, height: f32) -> vec3<f32> {
    let much = length(lean);
    let curve = min(much,1.0)*material.push.x;
    if (curve < 0.0001) { return vec3<f32>(0.0); }
    let h = clamp(height,0.0,1.0);
    let arc = min(h,1.45/curve);
    let turn = arc*curve;
    let along = (1.0-cos(turn))/curve+(h-arc)*sin(turn);
    let up = sin(turn)/curve+(h-arc)*cos(turn);
    let way = lean/much*along;
    return vec3<f32>(way.x,up-h,way.y);
}

// grass_turn turns a direction with the blade.
fn grass_turn(v: vec3<f32>, lean: vec2<f32>, height: f32) -> vec3<f32> {
    let much = length(lean);
    let turn = min(min(much,1.0)*material.push.x*clamp(height,0.0,1.0),1.45);
    if (turn < 0.0001) { return v; }
    let axis = vec3<f32>(lean.y,0.0,-lean.x)/much;
    return v*cos(turn)+cross(axis,v)*sin(turn)+axis*(dot(axis,v)*(1.0-cos(turn)));
}
