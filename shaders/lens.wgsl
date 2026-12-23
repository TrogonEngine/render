// Auto exposure and depth of field, between the HDR scene and bloom.
#include "frame.wgsl"
#include "lens_pass.wgsl"
#include "fullscreen.wgsl"

@vertex
fn vs_main(@builtin(vertex_index) i: u32) -> @builtin(position) vec4<f32> {
    return fullscreen(i, 0.0);
}

const TILES: i32 = 16;

// fs_tiles (god3.exposure_tiles) draws 16 by 16 texels: the mean logarithm
// of the luminance in each part of the image, over 4 by 4 taps.
@fragment
fn fs_tiles(@builtin(position) pos: vec4<f32>) -> @location(0) vec4<f32> {
    var sum = 0.0;
    for (var i = 0; i < 16; i = i + 1) {
        let uv = (floor(pos.xy) + (vec2<f32>(f32(i % 4), f32(i / 4)) + 0.5) / 4.0) / f32(TILES);
        let c = textureSampleLevel(lens_src, lens_sampler, target_uv(uv * frame.viewport.xy), 0.0).rgb;
        sum = sum + log2(clamp(dot(c, vec3<f32>(0.2126, 0.7152, 0.0722)), 1e-5, 1e5));
    }
    return vec4<f32>(sum / 16.0, 0.0, 0.0, 1.0);
}

// fs_measure (god3.exposure) draws one texel: the exposure in EV. It moves
// from the last one towards the one that makes the image's mean middle
// grey.
@fragment
fn fs_measure(@builtin(position) pos: vec4<f32>) -> @location(0) vec4<f32> {
    var sum = 0.0;
    var total=0.0;
    for (var i = 0; i < TILES * TILES; i = i + 1) {
        let pixel=vec2<i32>(i%TILES,i/TILES);
        let offset=(vec2<f32>(pixel)+0.5)/f32(TILES)-0.5;
        let weight=mix(1.0,exp(-18.0*dot(offset,offset)),frame.optics.z);
        sum+=weight*textureLoad(lens_src,pixel,0).r;
        total+=weight;
    }
    let goal = clamp(log2(0.18) - sum / total, frame.exposure.x, frame.exposure.y);
    let last = textureLoad(lens_last, vec2<i32>(0), 0).r;
    let share = select(frame.exposure.w, frame.exposure.z, goal < last);
    return vec4<f32>(mix(last, goal, share), 0.0, 0.0, 1.0);
}

// fs_keep stores it for the next frame.
@fragment
fn fs_keep(@builtin(position) pos: vec4<f32>) -> @location(0) vec4<f32> {
    return textureLoad(lens_src, vec2<i32>(0), 0);
}

// The distance along the view of what pixel px shows.
fn distance_at(p: vec2<f32>) -> f32 {
    let q = clamp(vec2<i32>(p), vec2<i32>(0), vec2<i32>(frame.viewport.xy) - vec2<i32>(1));
    let depth = textureLoad(lens_depth, q, 0);
    let at = frame.inv_proj[2].zw * max(depth, 1e-7) + frame.inv_proj[3].zw;
    return -at.x / at.y;
}

// The radius in pixels that a point at dist is blurred to, by the thin
// lens; frame.focus.y is that of a point infinitely far.
fn blur_radius(dist: f32) -> f32 {
    return min(frame.focus.y * abs(1.0 - frame.focus.x / dist), frame.focus.z);
}

#include "pupil.wgsl"

const BLUR_TAPS: i32 = 48;

// fs_gather (god3.dof_gather) blurs the image at half its size: every tap on a
// spiral counts as far as its own disk reaches this pixel. Alpha is how
// much of the pixel nearer, blurred things cover.
@fragment
fn fs_gather(@builtin(position) pos: vec4<f32>) -> @location(0) vec4<f32> {
    let p = pos.xy * 2.0;
    let dist = distance_at(p);
    let own = blur_radius(dist);
    var sum = textureSampleLevel(lens_src, lens_sampler, target_uv(p), 0.0).rgb;
    var total = 1.0;
    var near = 0.0;
    for (var i = 1; i <= BLUR_TAPS; i = i + 1) {
        let r = sqrt(f32(i) / f32(BLUR_TAPS)) * frame.focus.z;
        let a = f32(i) * 2.3999632;
        var axis = vec2<f32>(cos(a),sin(a));
        if frame.iris.w>0.0 {axis=pupil(p,axis,a);}
        let q = p + axis * r;
        let d = distance_at(q);
        var reach = blur_radius(d);
        let behind = d > dist * 1.02;
        if (behind) {
            // What lies behind must not bleed over a sharper pixel.
            reach = min(reach, own * 2.0);
        }
        let m = smoothstep(r - 1.0, r + 1.0, reach);
        sum = sum + mix(sum / total, textureSampleLevel(lens_src, lens_sampler, target_uv(q), 0.0).rgb, m);
        total = total + 1.0;
        near = near + select(0.0, m, d < dist * 0.98);
    }
    return vec4<f32>(sum / total, clamp(near / f32(BLUR_TAPS) * 2.0, 0.0, 1.0));
}

// fs_focus (god3.dof) lays the blurred image over the sharp one.
@fragment
fn fs_focus(@builtin(position) pos: vec4<f32>) -> @location(0) vec4<f32> {
    let size = vec2<f32>(textureDimensions(lens_src));
    let half = ceil(frame.viewport.xy * 0.5);
    let blurred = textureSampleLevel(lens_src, lens_sampler, clamp(pos.xy * 0.5, vec2<f32>(0.5), half - 0.5) / size, 0.0);
    let own = smoothstep(0.5, 2.0, blur_radius(distance_at(pos.xy)));
    return vec4<f32>(blurred.rgb, max(own, blurred.a));
}
