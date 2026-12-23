// Isolated, expanding wave fronts. Each impact fades out before the
// radius reaches a cell boundary. Offsetting two grids keeps the spacing
// irregular without sampling all eight neighbours for every fragment.
fn drop_slope(p: vec2<f32>, time: f32) -> vec2<f32> {
    let cell = floor(p);
    var h = fract(cell.xyx * vec3<f32>(0.1031,0.1030,0.0973));
    h += vec3<f32>(dot(h,h.yzx+vec3<f32>(33.33)));
    let seed = fract((h.xxy+h.yzz)*h.zyx);
    let age = fract(time + seed.z);
    let delta = fract(p) - (vec2<f32>(0.28) + 0.44*seed.xy);
    let r = length(delta);
    let d = (r-0.30*age)*31.0;
    let wave = sin(d*3.2)*max(0.0,1.0-abs(d)*0.56);
    let envelope = smoothstep(0.0,0.08,age)*(1.0-smoothstep(0.22,0.72,age));
    return delta * (envelope*wave/max(r,0.002));
}
