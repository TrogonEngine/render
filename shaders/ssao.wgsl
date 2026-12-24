// Screen-space ambient occlusion (god3.ssao, §6 indoor lighting): a
// normal-oriented hemisphere of 8 or 12 samples around each pixel's view-space
// position, rotated per pixel by a 4x4 pattern the opaque pass blurs away.
// The green channel is the sun's contact shadow: a short ray march
// through the depth buffer towards the sun, which catches the small
// contacts a shadow map is too coarse for (feet on the floor, a cup on a
// table).
#include "frame.wgsl"
#include "ao_pass.wgsl"
#include "fullscreen.wgsl"



@vertex
fn vs_main(@builtin(vertex_index) i: u32) -> @builtin(position) vec4<f32> {
    return fullscreen(i, 0.0);
}

// A camera's projection, and its inverse, scale x and y and mix in nothing
// but depth, so a few of the 16 products are enough.
fn depth_at(px: vec2<i32>) -> f32 {
    let q = clamp(px, vec2<i32>(0), vec2<i32>(frame.viewport.xy) - vec2<i32>(1));
    return max(textureLoad(scene_depth, q, 0), 1e-7);
}

fn view_pos(px: vec2<i32>) -> vec3<f32> {
    let q = clamp(px, vec2<i32>(0), vec2<i32>(frame.viewport.xy) - vec2<i32>(1));
    return reconstruct(q, textureLoad(scene_depth, q, 0));
}

fn reconstruct(q: vec2<i32>, depth: f32) -> vec3<f32> {
    let d = max(depth, 1e-7);
    let uv = (vec2<f32>(q) + 0.5) * frame.viewport.zw;
#ifdef OBLIQUE
    // A clip plane tilts the near plane, so depth mixes in x and y too.
    let p = frame.inv_proj * vec4<f32>(uv.x * 2.0 - 1.0, 1.0 - uv.y * 2.0, d, 1.0);
    return p.xyz / max(p.w, 1e-6); // depth 0 lies past infinity
#endif
    let at = frame.inv_proj[2] * d + frame.inv_proj[3];
    let xy = vec2<f32>(frame.inv_proj[0].x * (uv.x * 2.0 - 1.0), frame.inv_proj[1].y * (1.0 - uv.y * 2.0));
    return vec3<f32>(xy + at.xy, at.z) / at.w;
}

// The view-space z of what the image shows at px: view_pos(px).z.
fn view_z(px: vec2<i32>) -> f32 {
#ifdef OBLIQUE
    return view_pos(px).z;
#endif
    let at = frame.inv_proj[2].zw * depth_at(px) + frame.inv_proj[3].zw;
    return at.x / at.y;
}

// Where a view-space point lies in the image (0 to 1), and its w.
fn image_uv(s: vec3<f32>) -> vec3<f32> {
    let at = frame.proj[2].xyw * s.z + frame.proj[3].xyw;
    let xy = vec2<f32>(frame.proj[0].x * s.x, frame.proj[1].y * s.y) + at.xy;
    return vec3<f32>(xy / at.z * vec2<f32>(0.5, -0.5) + 0.5, at.z);
}

@fragment
fn fs_main(@builtin(position) pos: vec4<f32>) -> @location(0) vec4<f32> {
    let px = vec2<i32>(pos.xy);
    let depth = textureLoad(scene_depth, px, 0);
    if (depth <= 0.0) {
        return vec4<f32>(1.0);
    }
    let p = reconstruct(px, depth);
    var ao = vec3<f32>(1.0,0.5,0.5);
    if (frame.soft.z > 0.5) {
        ao = occlusion(px, p);
    }
    var contact = 1.0;
    if (frame.soft.y > 0.0) {
        contact = contact_shadow(px, p);
    }
    return vec4<f32>(ao.x, contact, ao.yz);
}

const CONTACT_STEPS: i32 = 12;
const CONTACT_THICKNESS: f32 = 0.15;

fn contact_ray(px: vec2<i32>, p: vec3<f32>, l:vec3<f32>) -> f32 {
    let step = frame.soft.y / f32(CONTACT_STEPS);
    // Start a little off the surface, jittered per pixel.
    let jitter = f32((px.x & 3) * 4 + (px.y & 3)) / 16.0;
    // Thin bias in proportion to the distance, against self-shadowing.
    let bias = 0.002 * -p.z + 0.01;
    // Once the bias reaches the thickness no sample can pass both tests.
    if (bias >= CONTACT_THICKNESS) { return 1.0; }
    for (var i = 0; i < CONTACT_STEPS; i = i + 1) {
        let s = p + l * (step * (f32(i) + jitter + 0.5));
        let uv = image_uv(s);
        if (uv.z <= 0.0) {
            return 1.0;
        }
        if (uv.x < 0.0 || uv.y < 0.0 || uv.x > 1.0 || uv.y > 1.0) {
            return 1.0;
        }
        // In front of the ray (nearer the camera), but not by so much that
        // it is a separate object far in front.
        let gap = view_z(vec2<i32>(uv.xy * frame.viewport.xy)) - s.z;
        if (gap > bias && gap < CONTACT_THICKNESS) {
            // Fade out towards the ray's end so the shadow has no hard tip.
            return f32(i) / f32(CONTACT_STEPS);
        }
    }
    return 1.0;
}

// A finite solar disk sweeps a cone. Beyond a subpixel footprint
// integrate a symmetric set of directions on the disk. Nearby contacts
// stay sharp because these rays only separate with blocker distance.
fn contact_shadow(px: vec2<i32>, p: vec3<f32>) -> f32 {
    let light = normalize((frame.view * vec4<f32>(-frame.sun_dir.xyz, 0.0)).xyz);
    let radius = min(0.5,0.5*frame.soft.x);
    let pixels = radius*frame.soft.y*0.5*frame.viewport.y*frame.proj[1].y/max(-p.z,0.001);
    let center = contact_ray(px,p,light);
    if pixels < 0.35 {return center;}
    let axis = select(vec3<f32>(0.0,0.0,1.0), vec3<f32>(1.0,0.0,0.0), abs(light.z)>0.9);
    let u = normalize(cross(light,axis))*radius*0.7071;
    let v = cross(light,u);
    let rim = contact_ray(px,p,normalize(light+u))+contact_ray(px,p,normalize(light-u))+
              contact_ray(px,p,normalize(light+v))+contact_ray(px,p,normalize(light-v));
    return mix(center,0.2*(center+rim),smoothstep(0.35,1.0,pixels));
}

// Integrate cosine-weighted visibility between the two horizons of
// each view-aligned slice. The BA channels encode the bent view XY.
fn horizon_ao(px:vec2<i32>,p:vec3<f32>,n:vec3<f32>)->vec3<f32>{
    let v=normalize(-p);
    let r=frame.ao_settings.x;
    let pixels=clamp(0.5*r*frame.proj[1].y*frame.viewport.y/max(0.001,-p.z),2.0,128.0);
    let phase = select(0.0,frame.temporal_jitter.y*min(frame.output_size.y,frame.viewport.y)*0.5,game_filters());
    let spin=fract(dot(vec2<f32>(px),vec2<f32>(0.75487767,0.56984029))+phase);
    var visibility=0.0;
    var bent=n;
    for(var k=0;k<3;k++){
        let angle=3.14159265*(f32(k)+spin)/3.0;
        let axis=vec2<f32>(cos(angle),sin(angle));
        let tangent=normalize(cross(cross(v,vec3<f32>(axis,0.0)),v));
        let proj_n=vec2<f32>(dot(n,tangent),dot(n,v));
        let theta=atan2(proj_n.x,max(0.00001,proj_n.y));
        var piece=0.0;
        for(var side=0;side<2;side++){
            let sign_side=2.0*f32(side)-1.0;
            let end_angle=clamp(1.57079633+sign_side*theta,0.0,3.14159265);
            var horizon=cos(end_angle);
            for(var j=1;j<=5;j++){
                let t=f32(j)*0.2;
                let offset=axis*vec2<f32>(1,-1)*sign_side*max(1.0,pixels*t*t);
                let q=px+vec2<i32>(round(offset));
                if frame.ao_settings.w<0.5 && (any(q<vec2<i32>(0))||any(q>=vec2<i32>(frame.viewport.xy))){continue;}
                let delta=view_pos(q)-p;
                let len=length(delta);
                if len<0.00001 || len>=r {continue;}
                let c=(dot(delta,v)-frame.ao_settings.z)/len;
                horizon=max(horizon,mix(c,cos(end_angle),smoothstep(r*0.45,r,len)));
            }
            let h=sign_side*acos(clamp(horizon,-1.0,1.0));
            piece+=0.25*(cos(theta)+2.0*h*sin(theta)-cos(2.0*h-theta));
            bent-=tangent*(sign_side*max(0.0,horizon-cos(end_angle))/3.0);
        }
        visibility+=length(proj_n)*piece;
    }
    let ao=clamp(1.0-(1.0-visibility/3.0)*frame.ao_settings.y,0.0,1.0);
    return vec3<f32>(ao,normalize(bent).xy*0.5+0.5);
}

fn occlusion(px: vec2<i32>, p: vec3<f32>) -> vec3<f32> {
    // Prefer the closer depth at a silhouette. A clamped neighbour can
    // reconstruct a slightly different position even at the same pixel.
    // Test pixel coordinates before choosing the normal at the boundary.
    if (frame.viewport.x < 2.0 || frame.viewport.y < 2.0) { return vec3<f32>(1.0,0.5,0.5); }
    let r = view_pos(px + vec2<i32>(1, 0)) - p;
    let l = p - view_pos(px - vec2<i32>(1, 0));
    let d = view_pos(px + vec2<i32>(0, 1)) - p;
    let u = p - view_pos(px - vec2<i32>(0, 1));
    var dx = r;
    if (px.x + 1 >= i32(frame.viewport.x) || (px.x > 0 && abs(l.z) < abs(r.z))) {
        dx = l;
    }
    var dy = d;
    if (px.y + 1 >= i32(frame.viewport.y) || (px.y > 0 && abs(u.z) < abs(d.z))) {
        dy = u;
    }
    let normal = cross(dy, dx);
    if (dot(normal,normal) <= 0.0) { return vec3<f32>(1.0,0.5,0.5); }
    var n = normalize(normal);
    if (dot(n, -p) < 0.0) {
        n = -n;
    }
    if frame.soft.z>1.5 {return horizon_ao(px,p,n);}
    // The four reference taps each see a full hemisphere kernel.
    // Game filters combine all 16 rotation phases and need only 8 samples.
    var kernel = array<vec3<f32>, 12>(
        vec3<f32>(0.53, 0.18, 0.29), vec3<f32>(-0.41, 0.33, 0.21), vec3<f32>(0.10, -0.62, 0.35),
        vec3<f32>(-0.23, -0.30, 0.64), vec3<f32>(0.71, -0.22, 0.46), vec3<f32>(-0.66, -0.12, 0.52),
        vec3<f32>(0.15, 0.80, 0.41), vec3<f32>(-0.05, 0.12, 0.95), vec3<f32>(0.32, 0.41, 0.72),
        vec3<f32>(-0.48, 0.61, 0.40), vec3<f32>(0.25, -0.36, 0.18), vec3<f32>(-0.18, -0.71, 0.27));
    let pattern = f32((px.x & 3) * 4 + (px.y & 3)) / 16.0;
    let angle = pattern * 6.2831853;
    var taps = 12;
    var t: vec3<f32>;
    if (game_filters()) {
        taps = 8;
        // Rotate in the tangent plane to avoid a collapsed disk at grazing angles.
        let axis = select(vec3<f32>(0.0, 1.0, 0.0), vec3<f32>(1.0, 0.0, 0.0), abs(n.y) > 0.9);
        let tangent = normalize(cross(n, axis));
        t = tangent * cos(angle) + cross(n, tangent) * sin(angle);
    } else {
        let spin = vec3<f32>(cos(angle), sin(angle), 0.0);
        let tv = spin - n * dot(spin, n);
        if (length(tv) > 0.1) {
            t = normalize(tv);
        } else {
            t = normalize(cross(n, vec3<f32>(0.0, 1.0, 0.0)));
        }
    }
    let b = cross(n, t);
    let inv_radius = 1.0 / frame.ao_settings.x;
    var occluded = 0.0;
    for (var i = 0; i < taps; i = i + 1) {
        let k = kernel[i];
        let s = p + (t * k.x + b * k.y + n * k.z) * frame.ao_settings.x;
        let uv = image_uv(s);
        if (uv.z <= 0.0) { continue; }
        let outside = any(uv.xy < vec2<f32>(0.0)) || any(uv.xy >= vec2<f32>(1.0));
        if (frame.ao_settings.w < 0.5 && outside) {
            continue;
        }
        let z = view_z(vec2<i32>(uv.xy * frame.viewport.xy));
        if (!game_filters()) {
            if (z >= s.z + frame.ao_settings.z) {
                occluded += clamp(frame.ao_settings.x / max(abs(p.z - z), 1e-4), 0.0, 1.0);
            }
            continue;
        }
        // Fade across the receiver bias and the outer reach rather
        // than exposing the outline of every tap on broad planar walls.
        let separation = abs(p.z - z) * inv_radius;
        let range = inverseSqrt(1.0 + separation * separation);
        let penetration = (z - s.z - frame.ao_settings.z) * inv_radius;
        occluded += range * smoothstep(0.0, 0.08, penetration);
    }
    let ao = 1.0 - occluded / f32(taps);
    return vec3<f32>(clamp(1.0 - (1.0 - ao * ao) * frame.ao_settings.y, 0.0, 1.0),0.5,0.5);
}
