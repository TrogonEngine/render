// All radii are in native output pixels. Sample only inside the drawn scene,
// even when its textures are allocated for a larger viewport.
fn lens_depth(uv: vec2<f32>) -> f32 {
    let p = clamp(uv * frame.viewport.xy, vec2<f32>(0.0), frame.viewport.xy - vec2<f32>(1.0));
    return textureLoad(fog_depth, vec2<i32>(p), 0);
}

fn lens_distance(clip: vec4<f32>) -> f32 {
    let v = frame.inv_proj * clip;
    return abs(v.z) / max(abs(v.w), 1e-7);
}

fn lens_clip(uv: vec2<f32>, depth: f32) -> vec4<f32> {
    return vec4<f32>(uv.x*2.0-1.0, 1.0-uv.y*2.0, depth, 1.0);
}

fn lens_tap(uv: vec2<f32>, z: f32) -> vec4<f32> {
    let other = lens_distance(lens_clip(uv, lens_depth(uv)));
    // Reject large depth discontinuities on either side of a silhouette.
    let weight = 1.0-smoothstep(0.06,0.26,abs(other-z)/max(max(z,other),0.001));
    if (weight <= 0.0) { return vec4<f32>(0.0); }
    let c = textureSampleLevel(hdr, post_sampler, target_uv(uv*frame.viewport.xy), 0.0).rgb;
    return vec4<f32>(c*weight,weight);
}

// Return filtered linear radiance and how much of the original FXAA pass
// to keep. Gather both effects together rather than blurring a blurred image.
fn lens_filter(uv: vec2<f32>, center: vec3<f32>) -> vec4<f32> {
    let clear = vec4<f32>(center,1.0);
    if (frame.shutter.x <= 0.0 && frame.defocus.y <= 0.0) { return clear; }
    let clip = lens_clip(uv,lens_depth(uv));
    let z = lens_distance(clip);
    var travel = vec2<f32>(0.0);
    if (frame.shutter.x > 0.0 && z > frame.shutter.z) {
        var prev = frame.previous_clip * clip;
#ifdef EDGE_INPUT
        if (frame.motion_active != 0u) {
            // The HUD is composed after AA. This pass binds motion at prompt.
            let p = min(vec2<i32>(uv*frame.viewport.xy),vec2<i32>(frame.viewport.xy)-vec2<i32>(1));
            let v = textureLoad(prompt,p,0);
            if (v.w < 0.0) { prev = clip; }
            if (v.w > 0.0) { prev = vec4<f32>(clip.xy + v.xy, v.z, 1.0); }
        }
#endif
        if (prev.w > 0.0001) {
            let delta = (prev.xy/prev.w-clip.xy)*vec2<f32>(0.5,-0.5)*frame.output_size.xy;
            let fade = smoothstep(frame.shutter.z,max(0.0001,1.5*frame.shutter.z),z);
            travel = delta * (0.5*fade*min(frame.shutter.x,frame.shutter.y/max(length(delta),0.001)));
        }
    }
    let radius = min(12.0,frame.defocus.y*abs(1.0-frame.defocus.x/max(z,0.001)));
    let extent = length(travel)+radius;
    if (extent < 0.4) { return clear; }

    // Fade in each extra pair continuously as speed changes. Use at
    // least three directions when defocus dominates to avoid a line blur.
    let budget = min(frame.shutter.w,max(extent,1.0+2.0*smoothstep(0.25,0.9,radius)));
    let pairs = i32(ceil(budget));
    var result = vec4<f32>(center,1.0);
    var axis = vec2<f32>(0.8660254,0.5);
    for (var i = 0; i < pairs; i = i+1) {
        // Opposite sample pairs keep the shutter centred. Distribute the
        // defocus taps over a disc, advancing by the golden angle.
        let weight = min(1.0,budget-f32(i));
        let u = min(1.0,(f32(i)+1.0)/budget);
        let step_uv = (travel*u + axis*(radius*sqrt(u)))*frame.output_size.zw;
        result += weight*(lens_tap(uv+step_uv,z) + lens_tap(uv-step_uv,z));
        axis = vec2<f32>(-0.737369*axis.x-0.675490*axis.y,0.675490*axis.x-0.737369*axis.y);
    }
    let coverage = smoothstep(0.4,1.35,extent)*min(1.0,0.5*(result.w-1.0));
    return vec4<f32>(mix(center,result.rgb/result.w,coverage),1.0-coverage);
}

fn lens_grade(rgb: vec3<f32>) -> vec3<f32> {
    if (all(frame.grade.xyz == vec3<f32>(0.0))) { return rgb; }
    let y = dot(rgb,vec3<f32>(0.2126,0.7152,0.0722));
    let chroma = max(rgb.r,max(rgb.g,rgb.b))-min(rgb.r,min(rgb.g,rgb.b));
    let vibrant = rgb + (rgb-vec3<f32>(y))*frame.grade.z*(1.0-chroma);
    let tone = vibrant + frame.grade.y*vibrant*(1.0-vibrant)*(2.0*vibrant-1.0);
    return clamp(tone,vec3<f32>(0.0),vec3<f32>(1.0));
}
