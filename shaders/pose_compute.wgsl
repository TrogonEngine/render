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
