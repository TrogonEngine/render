struct Ground {
    film: vec4<f32>, // damp, snow, foam, exposure
    water: vec3<f32>, // bed elevation, depth, refracted irradiance
};

fn sample_ground(world:vec2<f32>) -> Ground {
    let patch = frame.ground_patch;
    let q = (world-patch.xy)*patch.z;
    var g = Ground(vec4<f32>(0.0),vec3<f32>(0.0,-1.0,0.0));
    if (patch.w<2.0 || any(q<vec2<f32>(0.0)) || any(q>vec2<f32>(patch.w-1.0))) {return g;}
    let size = u32(patch.w);
    let base = min(vec2<u32>(q),vec2<u32>(size-2u));
    let f = q-vec2<f32>(base);
    g.water = vec3<f32>(0.0);
    for(var i=0u;i<4u;i++){
        let step = vec2<u32>(i&1u,i>>1u);
        let w = select(1.0-f,f,step==vec2<u32>(1u));
        let cell = base+step;
        let raw = ltc_table[frame.ground_offset+cell.y*size+cell.x];
        g.film += unpack4x8unorm(raw.w)*(w.x*w.y);
        g.water += bitcast<vec3<f32>>(raw.xyz)*(w.x*w.y);
    }
    return g;
}
