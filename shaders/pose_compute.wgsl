// One invocation per joint. The first record holds frame count, joints
// per palette, time since the last rebase, and the total output count.
// Remaining records contain each actor's phase and signed playback rate.
@group(0) @binding(0) var<storage, read> pose_input: array<vec4<f32>>;
@group(0) @binding(1) var<storage, read> pose_samples: array<mat4x4<f32>>;
@group(0) @binding(2) var<storage, read_write> pose_output: array<mat4x4<f32>>;

@compute @workgroup_size(64)
fn cs_pose(@builtin(global_invocation_id) id: vec3<u32>) {
    let header = pose_input[0];
    if (id.x >= u32(header.w)) { return; }
    let joints = u32(header.y);
    let actor = id.x / joints;
    let joint = id.x % joints;
    let track = pose_input[actor + 1u];
    let time = track.x + track.y * header.z;
    let frame = time - floor(time / header.x) * header.x;
    let left = u32(frame) % u32(header.x);
    let right = (left + 1u) % u32(header.x);
    let a = pose_samples[left * joints + joint];
    let b = pose_samples[right * joints + joint];
    let t = fract(frame);
    pose_output[id.x] = mat4x4<f32>(mix(a[0], b[0], t), mix(a[1], b[1], t),
                                    mix(a[2], b[2], t), mix(a[3], b[3], t));
}

// For motion, pose_samples is the live raster buffer. Read the previous
// frame before cs_pose overwrites it, then read the current frame after.
// Instance models follow these two arrays in pose_output.
@compute @workgroup_size(64)
fn cs_previous(@builtin(global_invocation_id) id: vec3<u32>) {
    if (id.x < u32(pose_input[0].w)) {
        pose_output[id.x] = pose_samples[id.x];
    }
}

@compute @workgroup_size(64)
fn cs_current(@builtin(global_invocation_id) id: vec3<u32>) {
    let count = u32(pose_input[0].w);
    if (id.x < count) {
        pose_output[count + id.x] = pose_samples[id.x];
    }
}

// Packet producers can already have supplied exact final matrices. Copy
// the selected palette without interpolation, including all float bits.
@compute @workgroup_size(64)
fn cs_gather(@builtin(global_invocation_id) id: vec3<u32>) {
    let header = pose_input[0];
    if (id.x >= u32(header.w)) { return; }
    let joints = u32(header.y);
    let actor = id.x / joints;
    let sample = u32(pose_input[actor + 1u].x);
    pose_output[id.x] = pose_samples[sample * joints + id.x % joints];
}

// Rodrigues rotation in model space. Only the translation column gets
// pivot compensation and linear displacement.
fn rotate_joint(v: vec3<f32>, axis: vec3<f32>, s: f32, c: f32) -> vec3<f32> {
    return v * c + cross(axis, v) * s + axis * (dot(axis, v) * (1.0 - c));
}

@compute @workgroup_size(64)
fn cs_oscillate(@builtin(global_invocation_id) id: vec3<u32>) {
    let header = pose_input[0];
    if (id.x >= u32(header.w)) { return; }
    let joints = u32(header.y);
    let track = pose_input[1u + id.x / joints];
    let time = track.x + track.y * header.z;
    let frame = time - floor(time / header.x) * header.x;
    let first = 2u * (id.x % joints);
    let rest = pose_samples[first];
    let params = pose_samples[first + 1u];
    let axis = params[0].xyz;
    let pivot = params[1].xyz;
    let wave = sin(6.28318530718 * (frame / header.x + params[1].w));
    let angle = wave * params[0].w;
    let s = sin(angle);
    let c = cos(angle);
    let moved = rotate_joint(rest[3].xyz - pivot, axis, s, c) + pivot + params[2].xyz * wave;
    pose_output[id.x] = mat4x4<f32>(
        vec4<f32>(rotate_joint(rest[0].xyz, axis, s, c), 0.0),
        vec4<f32>(rotate_joint(rest[1].xyz, axis, s, c), 0.0),
        vec4<f32>(rotate_joint(rest[2].xyz, axis, s, c), 0.0),
        vec4<f32>(moved, 1.0));
}

// A program stores local rest, inverse bind and ancestry per joint, followed
// by variable-length layers. Each layer has parameters, channel coefficients
// and optionally local keyframes. The actor's controls follow the track table.
fn pose_blend(a: mat4x4<f32>, b: mat4x4<f32>, w: f32) -> mat4x4<f32> {
    return mat4x4<f32>(mix(a[0], b[0], w), mix(a[1], b[1], w),
                        mix(a[2], b[2], w), mix(a[3], b[3], w));
}

// Small errors in native trigonometric instructions accumulate as scale
// drift along deep joint chains. Reduce to the nearest quarter turn and
// evaluate both terms on [-pi/4, pi/4] using the same reduced angle.
fn joint_sincos(angle: f32) -> vec2<f32> {
    if (abs(angle) > 131072.0) {
        return normalize(vec2<f32>(sin(angle), cos(angle)));
    }
    let k = round(angle * 0.63661977237);
    // Split pi/2 so the first two products (201*k and 127*k
    // scaled by powers of two) are exact for |k| <= 83443.
    let hi = angle - k * 1.5703125;
    let x = (hi - k * 0.000484466552734375) + k * 0.00000063975783782;
    let z = x * x;
    // Horner evaluation of sin(x)/x and cos(x) in parallel.
    var p = vec2<f32>(-1.0/39916800.0, -1.0/3628800.0);
    p = vec2<f32>( 1.0/362880.0,  1.0/40320.0) + z * p;
    p = vec2<f32>(-1.0/5040.0,   -1.0/720.0) + z * p;
    p = vec2<f32>( 1.0/120.0,     1.0/24.0) + z * p;
    p = vec2<f32>(-1.0/6.0,      -1.0/2.0) + z * p;
    let s = x + x * z * p.x;
    let c = 1.0 + z * p.y;
    let quadrant = i32(k) & 3;
    if (quadrant == 1) { return vec2<f32>(c, -s); }
    if (quadrant == 2) { return vec2<f32>(-s, -c); }
    if (quadrant == 3) { return vec2<f32>(-c, s); }
    return vec2<f32>(s, c);
}

fn pose_local(actor: u32, joint: u32, count: u32, cycle: f32) -> mat4x4<f32> {
    let controls = 1u + count + 2u * actor;
    let low = pose_input[controls];
    let high = pose_input[controls + 1u];
    let info = pose_samples[3u * joint + 2u][0];
    var local = pose_samples[3u * joint];
    var at = u32(info.y);
    for (var i = 0u; i < u32(info.z); i = i + 1u) {
        let params = pose_samples[at];
        let factors = pose_samples[at + 1u];
        at = at + 2u;
        let weight = params[3].x + dot(factors[0], low) + dot(factors[1], high);
        let phase = fract(params[1].w + params[2].w * cycle);
        let n = u32(params[3].y);
        if (n != 0u) {
            let frame = phase * f32(n);
            let j = u32(frame) % n;
            let sampled = pose_blend(pose_samples[at + j], pose_samples[at + (j + 1u) % n], fract(frame));
            at = at + n;
            local = pose_blend(local, sampled, clamp(weight, 0.0, 1.0));
        } else {
            var scale = clamp(weight, -1.0, 1.0);
            if (params[2].w != 0.0) {
                scale = scale * joint_sincos(6.28318530718 * phase).x;
            }
            let axis = params[0].xyz;
            let pivot = params[1].xyz;
            let angle = scale * params[0].w;
            let sc = joint_sincos(angle);
            let s = sc.x;
            let c = sc.y;
            let moved = rotate_joint(local[3].xyz - pivot, axis, s, c) + pivot + params[2].xyz * scale;
            local = mat4x4<f32>(
                vec4<f32>(rotate_joint(local[0].xyz, axis, s, c), 0.0),
                vec4<f32>(rotate_joint(local[1].xyz, axis, s, c), 0.0),
                vec4<f32>(rotate_joint(local[2].xyz, axis, s, c), 0.0),
                vec4<f32>(moved, 1.0));
        }
    }
    return local;
}

// Keep complete actor palettes within one workgroup. Each round doubles
// the length of the evaluated parent chain using precomputed ancestor
// indices. Even a 128-joint chain needs only seven rounds.
var<workgroup> pose_chain: array<mat4x4<f32>, 128>;

@compute @workgroup_size(64)
fn cs_program(@builtin(workgroup_id) group: vec3<u32>, @builtin(local_invocation_index) lane: u32) {
    let header = pose_input[0];
    let joints = u32(header.y);
    let actors = u32(header.w) / joints;
    let capacity = 128u / joints;
    let first = group.x * capacity;
    let limit = min(actors - first, capacity) * joints;
    for (var k = lane; k < limit; k = k + 64u) {
        let actor = first + k / joints;
        let track = pose_input[1u + actor];
        let time = track.x + track.y * header.z;
        let frame = time - floor(time / header.x) * header.x;
        pose_chain[k] = pose_local(actor, k % joints, actors, frame / header.x);
    }
    let rounds = u32(pose_samples[2u][0].w);
    for (var d = 0u; d < rounds; d = d + 1u) {
        workgroupBarrier();
        var next: array<mat4x4<f32>, 2>;
        for (var k = lane; k < limit; k = k + 64u) {
            let joint = k % joints;
            let parent = u32(pose_samples[3u * joint + 2u][1u + d / 4u][d % 4u]);
            var current = pose_chain[k];
            if (parent > 0u) {
                current = pose_chain[k - joint + parent - 1u] * current;
            }
            next[k / 64u] = current;
        }
        workgroupBarrier();
        for (var k = lane; k < limit; k = k + 64u) {
            pose_chain[k] = next[k / 64u];
        }
    }
    for (var k = lane; k < limit; k = k + 64u) {
        let inverse_bind = pose_samples[3u * (k % joints) + 1u];
        pose_output[first * joints + k] = pose_chain[k] * inverse_bind;
    }
}
