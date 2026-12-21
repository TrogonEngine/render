// Sample the same field in all raster passes. The offset frequencies
// repeat over 1024 metres, including across floating-origin shifts.
fn wind_position(world: vec4<f32>, height: f32, tip: f32, bend: vec4<f32>) -> vec4<f32> {
    if (bend.w <= 0.0 || frame.wind_phase.w == 0.0) { return world; }
    var velocity = frame.wind.xy;
    for (var i=0u; i<u32(frame.wind.w); i=i+1u) {
        let path = frame.wind_paths[i];
        let flow = frame.wind_flows[i];
        let r = world.xz-path.xy;
        let axis = path.zw-path.xy;
        let gap = r-axis*clamp(dot(r,axis)*flow.z,0.0,1.0);
        velocity += flow.xy*(1.0-smoothstep(0.0,1.0,dot(gap,gap)*flow.w));
    }
    let time = frame.wind_phase.z;
    let p = (world.xz+frame.wind_phase.xy)*(6.2831853/1024.0);
    // Advect the broad front with the prevailing wind. The smaller
    // eddies travel obliquely through it, including inside channels.
    let moving = p-frame.wind.xy*(6.2831853/1024.0)*time;
    let wave = dot(moving,vec2<f32>(34.0,21.0))+time*0.45;
    let gust = sin(wave)+0.57*sin(dot(p,vec2<f32>(39.0,11.0))-time*2.92);
    let h = clamp(height,0.0,1.0);
    let sway = (bend.x+bend.y*h*h)*(0.43+frame.wind.z*gust*0.36);
    let flicker = sin(dot(p,vec2<f32>(124.0,73.0))+world.y*0.61-time*5.7+gust);
    let flutter = bend.z*clamp(tip,0.0,1.0);
    let flow = velocity/max(10.0,length(velocity));
    let shift = flow*(sway+flutter*(0.42+0.45*flicker));
    return world+vec4<f32>(shift.x,flutter*0.45*flicker*length(flow),shift.y,0.0);
}
