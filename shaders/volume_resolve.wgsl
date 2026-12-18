// Reconstruct the low-resolution radiance and transmittance together.
// Reject depth breaks before blending, including foliage against sky.
// Negative transmission signals that no matching ray was cached.
fn cached_air(uv: vec2<f32>, depth: f32) -> vec4<f32> {
    let p = uv*frame.viewport.xy;
    let pixel = min(vec2<i32>(p),vec2<i32>(frame.viewport.xy)-vec2<i32>(1));
    // At native resolution and for the 2x2 supersample grid the
    // coordinates are exact texel centres. Reuse the actual traced ray
    // at every even/even pixel, including the last odd-sized row.
    let aligned = all(frame.viewport.xy>=frame.output_size.xy);
    if (aligned && all(pixel%2==vec2<i32>(0))) {
#ifdef AIR_SAMPLES
        let traced = textureLoad(fog_depth,pixel,0);
        if abs(traced-depth) > 0.025*max(traced,depth) { return vec4<f32>(-1.0); }
#endif
        return textureLoad(air_buffer,pixel/2,0);
    }
    let coord = select((p-0.5)*0.5,vec2<f32>(pixel)*0.5,aligned);
    let base = vec2<i32>(floor(coord));
    let f = fract(coord);
    let last = vec2<i32>(frame.cloud_steps.yz)-vec2<i32>(1);
    var weight = 0.0;
    var sum = vec4<f32>(0.0);
    for (var j=0; j<4; j=j+1) {
        let step = vec2<i32>(j & 1,j >> 1);
        let w = select(1.0-f,f,step==vec2<i32>(1));
        if (w.x*w.y==0.0) {continue;}
        let q = clamp(base+step,vec2<i32>(0),last);
        let tap = textureLoad(fog_depth,q*2,0);
        let delta = abs(tap-depth)/max(1e-8,max(tap,depth));
        let k = w.x*w.y*(1.0-smoothstep(0.025,0.16,delta));
        sum += k*textureLoad(air_buffer,q,0);
        weight += k;
    }
    if (weight < 0.01) { return vec4<f32>(-1.0); }
    return sum/weight;
}

// Trace a missing layer directly. Keep a single integration site so the
// shader compiler need not inline the cloud and fog march for each miss.
fn resolve_layer(uv: vec2<f32>, depth: f32) -> vec4<f32> {
    if frame.cloud_steps.y > 0.0 {
        let air = cached_air(uv,depth);
        if air.w >= 0.0 { return air; }
    }
    return atmosphere(uv,depth,fog_jitter(uv));
}

#ifdef AIR_SAMPLES
#include "air_samples.wgsl"
#endif

fn resolve_air(uv: vec2<f32>, radiance: vec3<f32>) -> vec4<f32> {
    let clear = vec4<f32>(0.0,0.0,0.0,1.0);
    if (frame.air_color.w <= 0.0 && frame.cloud_layer.z <= 0.0 && frame.daylight.x <= 0.0) { return clear; }
    let pixel = min(vec2<i32>(uv*frame.viewport.xy),vec2<i32>(frame.viewport.xy)-vec2<i32>(1));
#ifdef AIR_SAMPLES
    // A depth prepass can pick the wrong side of a cutout, even when all
    // four colour samples agree. Use the actual post-geometry depths.
    let z = vec4<f32>(textureLoad(air_depth,pixel,0),textureLoad(air_depth,pixel,1),
                      textureLoad(air_depth,pixel,2),textureLoad(air_depth,pixel,3));
    let nearest = max(max(z.x,z.y),max(z.z,z.w));
    let farthest = min(min(z.x,z.y),min(z.z,z.w));
    // Keep sloped surfaces together. At a depth break use at most two
    // layers, splitting the four samples at the reverse-Z midpoint.
    let split = nearest-farthest > 0.025*nearest;
    let front = z > vec4<f32>(select(-1.0,(nearest+farthest)*0.5,split));
    let weights = select(vec4<f32>(0.0),vec4<f32>(1.0),front);
    let count = dot(weights,vec4<f32>(1.0));
    let near_z = dot(z,weights)/count;
    let near_air = resolve_layer(uv,near_z);
    if !split { return near_air; }
    let far_z = dot(z,vec4<f32>(1.0)-weights)/(4.0-count);
    let far_air = resolve_layer(uv,far_z);
    let mean = mix(far_air,near_air,count*0.25);
    // Recover mean(colour * transmission) from the resolved colour and
    // the foreground samples. Lens and bloom remain pixel-wide effects.
    var sum = vec3<f32>(0.0);
    // Use constant component indices on all shader targets.
    if front.x { sum += textureLoad(air_color,pixel,0).rgb; }
    if front.y { sum += textureLoad(air_color,pixel,1).rgb; }
    if front.z { sum += textureLoad(air_color,pixel,2).rgb; }
    if front.w { sum += textureLoad(air_color,pixel,3).rgb; }
    let correction = (sum-radiance*count)*(0.25*(near_air.w-far_air.w));
    return vec4<f32>(mean.rgb+correction*(1.0-frame.post.x),mean.w);
#else
    return resolve_layer(uv,textureLoad(fog_depth,pixel,0));
#endif
}
