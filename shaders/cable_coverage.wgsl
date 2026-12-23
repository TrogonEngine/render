// Area below an edge across a square pixel. The projected pixel has a
// trapezoidal density: linear integral in the middle, quadratic at corners.
fn cable_edge(d: f32, a: f32, b: f32) -> f32 {
    let x = abs(d);
    var tail = max(0.0,0.5-x/a);
    if b>1e-5*a && x>0.5*(a-b) {
        let t = max(0.0,0.5*(a+b)-x);
        tail = 0.5*(t/a)*(t/b);
    }
    return select(tail,1.0-tail,d>0.0);
}

fn cable_coverage(uv: vec2<f32>) -> f32 {
    let slope = abs(vec2<f32>(dpdx(uv.x),dpdy(uv.x)));
    let a = max(1e-10,max(slope.x,slope.y));
    let b = min(slope.x,slope.y);
    return clamp(cable_edge(uv.y-uv.x,a,b)-cable_edge(-uv.y-uv.x,a,b),0.0,1.0);
}
