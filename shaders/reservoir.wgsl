// Each bank has one record per half-resolution receiver. The previous
// bank is immutable throughout the dispatch, including across workgroups.
fn reservoir_address(cell: vec2<u32>, bank: u32) -> u32 {
    let size = (vec2<u32>(frame.viewport.xy)+1u)/2u;
    return (3u+4u*(bank-1u))*size.x*size.y + 4u*(cell.y*size.x+cell.x);
}

// Resample eight uniform candidates and re-evaluate nearby reservoirs at
// the new secondary hit. Only the winner needs a fresh visibility ray.
fn sample_lights(cell: vec2<u32>, receiver: vec3<f32>, inst: u32, p: vec3<f32>, n: vec3<f32>, eye: vec3<f32>) -> vec3<f32> {
    let count = frame.ray_light_count;
    var old = vec3<f32>(0.0);
    if (frame.ray_history != 0u) {old = ray_history_uv(receiver);}
    let seed = frame.reservoir_seed*17u;
    let normal = pack4x8unorm(vec4<f32>(n*0.5+0.5,0.0));
    var total = 0.0;
    var mass = 0.0;
    var selected = 0u;
    var value = vec3<f32>(0.0);
    var chosen = 0.0;
    for (var j=0u; j<11u; j++) {
        let rnd = hash2(cell,seed+j+21u);
        var k = u32(rnd.x*f32(count));
        var m = 1.0;
        var inv_pdf = f32(count);
        if (j>=8u) {
            if (old.z<=0.0) {break;}
            var q = vec2<i32>(old.xy*frame.target_size.xy*0.5);
            if (j>8u) {
                let sign_x = select(-1,1,rnd.x<0.5);
                q += select(vec2<i32>(sign_x,0),vec2<i32>(0,sign_x),j==10u);
            }
            if (any(q<vec2<i32>(0)) || any(q*2>=vec2<i32>(frame.viewport.xy))) {continue;}
            let at = reservoir_address(vec2<u32>(q),3u-frame.reservoir_bank);
            let tag = rt_out[at];
            if ((tag>>16u)!=count || rt_out[at+2u]!=inst) {continue;}
            let prev_n = unpack4x8unorm(rt_out[at+3u]).xyz*2.0-1.0;
            if (dot(prev_n,n)<0.95) {continue;}
            k = tag & 1023u;
            // Cap historical influence as visibility and light order change.
            m = min(f32((tag>>10u)&63u),select(4.0,12.0,j==8u));
            inv_pdf = bitcast<f32>(rt_out[at+1u]);
        }
        let rgb = local_target(k,p,n,eye);
        let lum = dot(rgb,vec3<f32>(0.2126,0.7152,0.0722));
        let weight = lum*inv_pdf*m;
        if (j>=8u && weight<=0.0) {continue;}
        mass += m;
        total += weight;
        if (rnd.y*total<weight) {
            selected = k;
            value = rgb;
            chosen = lum;
        }
    }
    if (chosen<=0.0) {return vec3<f32>(0.0);}
    let correction = total/(mass*chosen);
    let dest = reservoir_address(cell,frame.reservoir_bank);
    rt_out[dest] = (count<<16u) | (u32(mass)<<10u) | selected;
    rt_out[dest+1u] = bitcast<u32>(correction);
    rt_out[dest+2u] = inst;
    rt_out[dest+3u] = normal;
    return min(value*correction*local_visibility(selected,p,n),vec3<f32>(65000.0));
}
