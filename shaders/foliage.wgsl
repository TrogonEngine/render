#include "reflection_direction.wgsl"
// Include with frame.wgsl, lit_pass.wgsl and screen_shadows.wgsl.
#include "cloud_shadow.wgsl"

// A small PCF footprint keeps leaf cutouts legible and limits the cost
// of sampling shadows on overlapping two-sided leaves.
fn canopy_cascade(world: vec3<f32>, n: vec3<f32>, i: u32) -> f32 {
    let offset = n * frame.shadow.z * frame.cascade_texel[i];
    let pos = frame.cascades[i] * vec4<f32>(world+offset,1.0);
    let uv = pos.xy*vec2<f32>(0.5,-0.5)+0.5;
    if (any(uv < vec2<f32>(0.0)) || any(uv > vec2<f32>(1.0)) || pos.z <= 0.0 || pos.z > 1.0) {
        return 1.0;
    }
    let z = pos.z + min(frame.shadow.y, frame.cascade_texel[i] / frame.cascade_depth[i]);
    let r = frame.shadow.x * 0.68;
    let x = vec2<f32>(r,0.0);
    let y = vec2<f32>(0.0,r);
    let a = textureSampleCompareLevel(shadow_map,shadow_sampler,uv-x,i32(i),z);
    let b = textureSampleCompareLevel(shadow_map,shadow_sampler,uv+x,i32(i),z);
    let c = textureSampleCompareLevel(shadow_map,shadow_sampler,uv-y,i32(i),z);
    let d = textureSampleCompareLevel(shadow_map,shadow_sampler,uv+y,i32(i),z);
    return 0.25*(a+b+c+d);
}

fn canopy_cascade_visibility(world: vec3<f32>, normal: vec3<f32>) -> f32 {
    if (frame.sun_dir.w < 0.5) { return 1.0; }
    let depth = -(frame.view*vec4<f32>(world,1.0)).z;
    // Offset towards the lit side even on the underside of a leaf.
    let n = select(normal,-normal,dot(normal,frame.sun_dir.xyz)>0.0);
    var near = 0.0;
    for (var i=0u; i<frame.counts.y; i=i+1u) {
        let far = frame.cascade_splits[i];
        if (depth <= far) {
            let shade = canopy_cascade(world,n,i);
            let blend = smoothstep(mix(near,far,0.87),far,depth);
            if (blend <= 0.0) { return shade; }
            var next = 1.0;
            if (i+1u < frame.counts.y) { next = canopy_cascade(world,n,i+1u); }
            return mix(shade,next,blend);
        }
        near = far;
    }
    return 1.0;
}

fn canopy_sun(world: vec3<f32>, normal: vec3<f32>) -> f32 {
    return canopy_cascade_visibility(world,normal)*cloud_visibility(world);
}

// Ambient visibility, then directional visibility. Keep direct light
// separate from SSAO so occluded leaves can still catch sunlight.
fn canopy_visibility(world: vec3<f32>, normal: vec3<f32>, pixel: vec2<f32>) -> vec2<f32> {
    let screen = screen_shadows(pixel);
    return vec2<f32>(screen.x,screen.y*canopy_sun(world,normal));
}

fn foliage_light(n: vec3<f32>, to_eye: vec3<f32>, visibility: vec2<f32>,
                 ambient: vec3<f32>, transmission: vec3<f32>) -> vec3<f32> {
    let l = -frame.sun_dir.xyz;
    let ndl = dot(n,l);
    let scatter = pow(max(0.0,dot(-to_eye,l)),4.0);
    let front = max(0.0,0.78*ndl+0.22);
    let through = transmission*(max(0.0,-ndl)*0.72+scatter*0.56);
    return ambient*visibility.x + frame.sun_color.rgb*visibility.y*(vec3<f32>(front)+through);
}

// The waxy cuticle reflects a broad patch of sky even in shadow.
// A narrower lobe tracks direct light on the viewer-facing surface.
fn foliage_sheen(normal: vec3<f32>, eye: vec3<f32>, visibility: vec2<f32>) -> vec3<f32> {
    let n = select(-normal,normal,dot(normal,eye)>0.0);
    let ray = reflected_direction(-eye,n);
    let glancing = pow(1.0-clamp(dot(eye,n),0.0,1.0),4.0);
    let sky = smoothstep(-0.12,0.78,ray.y)*visibility.x;
    let sun = pow(clamp(dot(ray,-frame.sun_dir.xyz),0.0,1.0),27.0)*visibility.y;
    return vec3<f32>(0.38,0.56,0.64)*sky*(0.009+0.062*glancing)
        + frame.sun_color.rgb*sun*(0.065+0.13*glancing);
}

// Packed leaf masks use linear RGBA8: signed tangent slopes in RG,
// pigment value in B, and coverage in A. Averaging slopes in the mip
// chain progressively flattens fine ridges as the surface recedes.
// Use the smooth mesh normal for shadow bias and this one for shading.
fn foliage_detail_normal(n: vec3<f32>, tangent: vec3<f32>, rg: vec2<f32>, strength: f32) -> vec3<f32> {
    let u = tangent - n*dot(n,tangent);
    let t = u * inverseSqrt(max(dot(u,u), 1e-8));
    let slope = (rg * 2.0 - 1.0) * strength;
    return normalize(n + t*slope.x + cross(n,t)*slope.y);
}
