// Traced lighting, the smoothing passes with a trained network
// (gfx.LightTracing.Neural). cs_network looks at each pixel and its eight
// neighbours and chooses features and bandwidths; cs_blend1 to cs_blend16
// are an edge-stopping filter that uses them, after Isik et al. 2021,
// Interactive Monte Carlo Denoising using Affinity of Neural Features.
// Package pathdenoise trains it with the same arithmetic: change both.
#include "frame.wgsl"
#include "path_compute.wgsl"
#include "path_data.wgsl"
#include "path_gloss.wgsl"

const NET_IN: u32 = 14u;
const NET_HIDDEN: u32 = 4u; // groups of four
const NET_OUT: u32 = 9u;
const NET_ROW: u32 = 9u * NET_IN + 1u;
const NET_SECOND: u32 = NET_HIDDEN * NET_ROW;
const NET_THIRD: u32 = NET_SECOND + NET_HIDDEN * (4u * NET_HIDDEN + 1u);

// The network's results: a word of features for every pixel, then eight
// words with a byte for each of 30 parameters.
fn net_at(px: vec2<i32>) -> u32 { return u32(px.y) * path_word(10u) + u32(px.x); }
fn net_params(at: u32) -> u32 { return path_word(7u) + 8u * at; }

const NET_SIDE: u32 = 10u; // a workgroup's pixels and their neighbours
var<workgroup> net_in: array<array<vec4<f32>, 4>, 100>;

fn path_word(i: u32) -> u32 { return path_data[i]; }

fn net_share(l: vec2<f32>, v: vec2<f32>, e: f32) -> vec2<f32> {
    let s = sqrt(max(v, vec2<f32>(0.0)));
    return s / (l + s + 0.001 / e);
}

// The last value is the view distance, 0 for none.
fn net_look(px: vec2<i32>) -> array<vec4<f32>, 4> {
    var none: array<vec4<f32>, 4>;
    if (any(px < vec2<i32>(0)) || any(px >= path_size())) { return none; }
    let s = path_surface(path_at(path_surfaces(false), 3u, px));
    if (s.z <= 0.0) { return none; }
    let light = path_light(path_at(PATH_B, 4u, px));
    let past = unpack2x16float(path_word(path_at(path_history(false), 6u, px) + 4u));
    let e = path_float(15u);
    let l = max(vec2<f32>(path_luma(light.diffuse), path_luma(light.specular)), vec2<f32>(0.0));
    let away = clamp(past.y, 0.0, 60000.0);
    return array<vec4<f32>, 4>(
        vec4<f32>(e * l / (1.0 + e * l), net_share(l, light.extra, e)),
        vec4<f32>(s.rough, s.n),
        vec4<f32>(0.0, select(1.0, -1.0, s.kind == PATH_GLASS), s.diffuse, s.f0),
        vec4<f32>(1.0 / sqrt(max(past.x, 1.0)), away / (away + s.z), s.z, 0.0));
}

fn net_bend(v: vec4<f32>) -> vec4<f32> { return select(v, 0.1 * v, v < vec4<f32>(0.0)); }

@compute @workgroup_size(8, 8)
fn cs_network(@builtin(global_invocation_id) id: vec3<u32>, @builtin(workgroup_id) group: vec3<u32>,
    @builtin(local_invocation_id) local: vec3<u32>, @builtin(local_invocation_index) index: u32) {
    let corner = vec2<i32>(group.xy * 8u) - 1;
    for (var i = index; i < NET_SIDE * NET_SIDE; i += 64u) {
        net_in[i] = net_look(corner + vec2<i32>(i32(i % NET_SIDE), i32(i / NET_SIDE)));
    }
    workgroupBarrier();
    let px = vec2<i32>(id.xy);
    if (any(px >= path_size())) { return; }
    let centre = (local.y + 1u) * NET_SIDE + local.x + 1u;
    let z = net_in[centre][3].z;
    let to = net_at(px);
    if (z <= 0.0) {
        path_net[to] = 0u;
        return;
    }

    // Written out: compilers keep vectors in registers, but not arrays.
    var h0 = path_weights[NET_ROW - 1u];
    var h1 = path_weights[2u * NET_ROW - 1u];
    var h2 = path_weights[3u * NET_ROW - 1u];
    var h3 = path_weights[4u * NET_ROW - 1u];
    for (var k = 0u; k < 9u; k++) {
        let cell = centre + k % 3u + (k / 3u) * NET_SIDE - NET_SIDE - 1u;
        let d = net_in[cell][3];
        if (d.z <= 0.0) { continue; }
        let a = net_in[cell][0];
        let b = net_in[cell][1];
        let c = vec4<f32>(clamp(8.0 * (d.z - z) / z, -1.0, 1.0), net_in[cell][2].yzw);
        let at = k * NET_IN;
        h0 += net_tap(at, a, b, c, d.xy);
        h1 += net_tap(at + NET_ROW, a, b, c, d.xy);
        h2 += net_tap(at + 2u * NET_ROW, a, b, c, d.xy);
        h3 += net_tap(at + 3u * NET_ROW, a, b, c, d.xy);
    }
    h0 = net_bend(h0);
    h1 = net_bend(h1);
    h2 = net_bend(h2);
    h3 = net_bend(h3);
    let s0 = net_bend(net_layer(NET_SECOND, h0, h1, h2, h3));
    let s1 = net_bend(net_layer(NET_SECOND + 17u, h0, h1, h2, h3));
    let s2 = net_bend(net_layer(NET_SECOND + 34u, h0, h1, h2, h3));
    let s3 = net_bend(net_layer(NET_SECOND + 51u, h0, h1, h2, h3));
    path_net[to] = pack4x8snorm(tanh(clamp(net_layer(NET_THIRD, s0, s1, s2, s3), vec4<f32>(-20.0), vec4<f32>(20.0))));
    for (var g = 1u; g < NET_OUT; g++) {
        let v = net_layer(NET_THIRD + g * 17u, s0, s1, s2, s3);
        path_net[net_params(to) + g - 1u] = pack4x8unorm(1.0 / (1.0 + exp(-clamp(v, vec4<f32>(-20.0), vec4<f32>(20.0)))));
    }
}

fn net_four(i: u32, v: vec4<f32>) -> vec4<f32> {
    return path_weights[i] * v.x + path_weights[i + 1u] * v.y + path_weights[i + 2u] * v.z + path_weights[i + 3u] * v.w;
}

fn net_tap(i: u32, a: vec4<f32>, b: vec4<f32>, c: vec4<f32>, d: vec2<f32>) -> vec4<f32> {
    return net_four(i, a) + net_four(i + 4u, b) + net_four(i + 8u, c) + path_weights[i + 12u] * d.x + path_weights[i + 13u] * d.y;
}

fn net_layer(i: u32, a: vec4<f32>, b: vec4<f32>, c: vec4<f32>, d: vec4<f32>) -> vec4<f32> {
    return net_four(i, a) + net_four(i + 4u, b) + net_four(i + 8u, c) + net_four(i + 12u, d) + path_weights[i + 16u];
}

fn net_blend(px: vec2<i32>, level: u32, source: u32, dest: u32) {
    let size = path_size();
    if (any(px >= size)) { return; }
    let here = path_surface(path_at(path_surfaces(false), 3u, px));
    var sum = path_light(path_at(source, 4u, px));
    if (here.z > 0.0) {
        let reach = 1 << level;
        let net = net_at(px);
        let mine = unpack4x8snorm(path_net[net]);
        // Three parameters for diffuse light, then three for highlights.
        let first = level * 6u;
        let a = unpack4x8unorm(path_net[net_params(net) + first / 4u]);
        let b = unpack4x8unorm(path_net[net_params(net) + first / 4u + 1u]);
        let even = first % 4u == 0u;
        let one = select(vec3<f32>(a.zw, b.x), a.xyz, even);
        let two = select(b.yzw, vec3<f32>(a.w, b.xy), even);
        let sharp = 8.0 * vec2<f32>(one.x * one.x, two.x * two.x);
        let apart = 32.0 * vec2<f32>(one.y * one.y, two.y * two.y);
        let open = vec2<f32>(one.z, two.z);

        let p = path_position(px, here.z, false);
        let l = vec2<f32>(path_luma(sum.diffuse), path_luma(sum.specular));
        let tolerance = 3.0 * sqrt(max(sum.extra, vec2<f32>(0.0))) + 0.002 * abs(l) + 0.00001;
        let facing_power = mix(256.0, 32.0, min(1.0, 2.0 * here.rough));
        var weight = vec2<f32>(1.0);
        for (var y = -1; y <= 1; y++) {
            for (var x = -1; x <= 1; x++) {
                if (x == 0 && y == 0) { continue; }
                let c = px + vec2<i32>(x, y) * reach;
                if (any(c < vec2<i32>(0)) || any(c >= size)) { continue; }
                let s = path_surface(path_at(path_surfaces(false), 3u, c));
                if (s.z <= 0.0 || s.kind != here.kind) { continue; }
                let facing = dot(s.n, here.n);
                let level_part = 1.0 - abs(dot(here.n, path_position(c, s.z, false) - p)) / (0.01 * here.z + 0.002);
                if (level_part <= 0.0 || facing <= 0.0) { continue; }
                var w = vec2<f32>(select(0.5, 0.25, x != 0 && y != 0) * level_part);
                w.x *= select(pow(facing, 32.0), 0.0, here.kind == PATH_GLASS);
                w.y *= pow(facing, facing_power) * max(0.0, 1.0 - 8.0 * abs(s.rough - here.rough));
                let other = path_light(path_at(source, 4u, c));
                let unlike = unpack4x8snorm(path_net[net_at(c)]) - mine;
                let gap = abs(vec2<f32>(path_luma(other.diffuse), path_luma(other.specular)) - l) / tolerance;
                w *= open * exp(-sharp * gap - apart * dot(unlike, unlike));
                sum.diffuse += other.diffuse * w.x;
                sum.specular += other.specular * w.y;
                sum.extra += other.extra * w * w;
                weight += w;
            }
        }
        sum.diffuse /= weight.x;
        sum.specular /= weight.y;
        sum.extra /= weight * weight;
    }
    let to = path_at(dest, 4u, px);
    let e = path_encode(sum);
    path_data[to] = e.x;
    path_data[to + 1u] = e.y;
    path_data[to + 2u] = e.z;
    path_data[to + 3u] = e.w;
}

@compute @workgroup_size(8, 8)
fn cs_blend1(@builtin(global_invocation_id) id: vec3<u32>) { net_blend(vec2<i32>(id.xy), 0u, PATH_B, PATH_A); }

@compute @workgroup_size(8, 8)
fn cs_blend2(@builtin(global_invocation_id) id: vec3<u32>) { net_blend(vec2<i32>(id.xy), 1u, PATH_A, PATH_B); }

@compute @workgroup_size(8, 8)
fn cs_blend4(@builtin(global_invocation_id) id: vec3<u32>) { net_blend(vec2<i32>(id.xy), 2u, PATH_B, PATH_A); }

@compute @workgroup_size(8, 8)
fn cs_blend8(@builtin(global_invocation_id) id: vec3<u32>) { net_blend(vec2<i32>(id.xy), 3u, PATH_A, PATH_B); }

@compute @workgroup_size(8, 8)
fn cs_blend16(@builtin(global_invocation_id) id: vec3<u32>) { net_blend(vec2<i32>(id.xy), 4u, PATH_B, PATH_A); }
