#include "frame.wgsl"
#include "air_filter_pass.wgsl"
#include "fullscreen.wgsl"

@vertex
fn vs_main(@builtin(vertex_index) i: u32) -> @builtin(position) vec4<f32> {
    return fullscreen(i,0.0);
}

struct FilteredAir {
    @location(0) air: vec4<f32>,
    @builtin(frag_depth) depth: f32,
};

// Relative reverse-Z differences are scale independent. Sky only
// matches sky, even at the far end of the terrain.
fn air_match(a: f32, b: f32) -> f32 {
    let delta = abs(a-b)/max(1e-8,max(a,b));
    return 1.0-smoothstep(0.015,0.085,delta);
}

@fragment
fn fs_main(@builtin(position) pos: vec4<f32>) -> FilteredAir {
    let p = vec2<i32>(pos.xy);
    let last = vec2<i32>(frame.cloud_steps.yz)-vec2<i32>(1);
    let depth = textureLoad(raw_depth,p*2,0);
    let center = textureLoad(raw_air,p,0);
    // Bilateral 3x3 tent filter. Track the valid neighbourhood bounds
    // to constrain history where local illumination or visibility changes.
    var lo = center;
    var hi = center;
    var sum = center*4.0;
    var total = 4.0;
    for (var i=0; i<9; i=i+1) {
        if i==4 { continue; }
        let offset = vec2<i32>(i%3-1,i/3-1);
        let q = clamp(p+offset,vec2<i32>(0),last);
        let w = air_match(depth,textureLoad(raw_depth,q*2,0)) *
                select(1.0,2.0,any(offset==vec2<i32>(0)));
        if w>0.0 {
            let air = textureLoad(raw_air,q,0);
            sum += air*w;
            total += w;
            lo = min(lo,air);
            hi = max(hi,air);
        }
    }
    let filtered = sum/total;
    let current = FilteredAir(filtered,depth);
    if frame.air_filter.x<=0.0 { return current; }

    // Each half-resolution ray starts at the centre of the even scene
    // texel. Undo that offset before gathering the prior half-size grid.
    let uv = (vec2<f32>(p*2)+0.5)*frame.viewport.zw;
    let stable = vec2<f32>(uv.x*2.0-1.0,1.0-uv.y*2.0)-frame.temporal_jitter.xy;
    let clip = frame.previous_clip*vec4<f32>(stable,depth,1.0);
    if clip.w<=0.0 { return current; }
    let ndc = clip.xyz/clip.w + vec3<f32>(frame.temporal_jitter.zw,0.0);
    if any(abs(ndc.xy)>vec2<f32>(1.0)) || ndc.z<0.0 || ndc.z>1.0 { return current; }
    let prev = (ndc.xy*vec2<f32>(0.5,-0.5)+0.5)*frame.viewport.xy;
    let coord = (prev-0.5)*0.5;
    let base = vec2<i32>(floor(coord));
    let f = fract(coord);
    var history = vec4<f32>(0.0);
    var weight = 0.0;
    for (var i=0; i<4; i=i+1) {
        let corner = vec2<i32>(i & 1,i >> 1);
        let q = base+corner;
        if any(q<vec2<i32>(0)) || any(q>last) { continue; }
        let factor = select(1.0-f,f,corner==vec2<i32>(1));
        let k = factor.x*factor.y*air_match(ndc.z,textureLoad(prior_depth,q,0));
        history += k*textureLoad(prior_air,q,0);
        weight += k;
    }
    if weight<0.01 { return current; }
    // Test the unclipped sample. Neighbourhood clipping alone can leave
    // the old beam behind when a spotlight sweeps across uniform fog.
    let prior = history/weight;
    let delta = prior.rgb-filtered.rgb;
    let power = max(0.0004,max(dot(filtered.rgb,filtered.rgb),dot(prior.rgb,prior.rgb)));
    let lighting = 1.0-smoothstep(0.05*0.05,0.25*0.25,dot(delta,delta)/power);
    let transmission = 1.0-smoothstep(0.015,0.1,abs(filtered.w-prior.w));
    let reuse = frame.air_filter.x*weight*lighting*transmission;
    return FilteredAir(mix(filtered,clamp(prior,lo,hi),reuse),depth);
}
