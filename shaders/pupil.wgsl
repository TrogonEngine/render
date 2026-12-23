// Radial boundary of the rotated entrance pupil. Off-axis rays see
// a foreshortened opening along the radius of the image (cat-eye bokeh).
fn pupil(p: vec2<f32>, direction: vec2<f32>, angle: f32) -> vec2<f32> {
    var edge = direction;
    if frame.iris.x >= 3.0 {
        // Each blade subtends an equal-area triangle. Sample uniformly
        // along the blade so that corners receive their share of rays.
        let sector = 6.2831853/frame.iris.x;
        let t = fract((angle-frame.iris.y)/sector+0.5)-0.5;
        let normal_angle = angle-t*sector;
        let normal = vec2<f32>(cos(normal_angle),sin(normal_angle));
        let tangent = vec2<f32>(-normal.y,normal.x);
        let blade = cos(0.5*sector)*normal+2.0*t*sin(0.5*sector)*tangent;
        edge = mix(blade,direction,frame.iris.z);
    }
    let field = p*frame.viewport.zw*2.0-1.0;
    let radial = field/max(length(field),0.0001);
    let squeeze = vec2<f32>(frame.iris.w,1.0);
    let axis = edge*squeeze;
    let loss = frame.focus.w*min(0.9,0.5*dot(field,field));
    return axis-radial*dot(radial,axis)*loss;
}
