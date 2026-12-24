// Lights the fog grid, sums it up from the camera, and lays it over the
// scene (god3.fog_volume_light, _sum and _draw). They share the bindings of
// the tone-mapping pass: hdr is the grid each reads, bloom the last frame's.
#include "frame.wgsl"
#include "post_pass.wgsl"
#include "fullscreen.wgsl"
#include "weather_fog.wgsl"
#include "fog.wgsl"

@vertex
fn vs_main(@builtin(vertex_index) i: u32) -> @builtin(position) vec4<f32> {
    return fullscreen(i, 0.0);
}

fn cell_dir(uv: vec2<f32>) -> vec3<f32> {
    let near = frame.inv_proj * vec4<f32>(uv.x * 2.0 - 1.0, 1.0 - uv.y * 2.0, 1.0, 1.0);
    return normalize((vec4<f32>(near.xyz / near.w, 0.0) * frame.view).xyz);
}

fn cell_phase(mu: f32, g: f32) -> f32 {
    return (1.0 - g * g) / pow(max(0.01, 1.0 + g * g - 2.0 * g * mu), 1.5);
}

// What a cell scatters toward the camera per metre, and its extinction.
@fragment
fn fs_light(@builtin(position) pos: vec4<f32>) -> @location(0) vec4<f32> {
    let pixel = floor(pos.xy);
    let tile = floor(pixel / FOG_CELLS);
    let slice = tile.y * 8.0 + tile.x;
    let cell = pixel - tile * FOG_CELLS;
    let media = textureLoad(hdr, vec2<i32>(pixel), 0);
    var out = vec4<f32>(0.0, 0.0, 0.0, media.a);
    if (media.a > 1e-6) {
        let dir = cell_dir((cell + frame.fog_shift.xy) / FOG_CELLS);
        let near = fog_edge(slice);
        let far = fog_edge(slice + 1.0);
        let d = mix(near, far, frame.fog_shift.z);
        let p = frame.camera_pos.xyz + dir * d;
        let z = -(frame.view * vec4<f32>(p, 1.0)).z;
        let g = frame.fog_ambient.w;
        var light = frame.fog_ambient.rgb;
        let half_step = dir * (0.25 * (far - near));
        // A quarter: the phase is 1 on average, and colours are pi times
        // less than the light that arrives.
        if (any(frame.sun_color.rgb > vec3<f32>(0.0))) {
            var seen = cloud_visibility(p);
            if (frame.sun_dir.w > 0.5) { seen *= fog_visibility(p, z, half_step, true); }
            light += frame.sun_color.rgb * (0.25 * seen * cell_phase(dot(dir, -frame.sun_dir.xyz), g));
        }
#ifdef TROGON_LIGHT_EXTRAS
        if (any(frame.moon_color.rgb > vec3<f32>(0.0))) {
            light += frame.moon_color.rgb * (0.25 * fog_moon_visibility(p, z) * moon_cloud_visibility(p) * cell_phase(dot(dir, -frame.moon_dir.xyz), g));
        }
#endif
        if (frame.fog_lamp_count > 0u) { light += 0.25 * local_fog(p, dir, g); }
        out = vec4<f32>(media.rgb * light, media.a);
    }
    if (frame.fog_grid.w > 0.0) {
        // Where this cell's centre was in the last frame's grid.
        let p = frame.camera_pos.xyz + cell_dir((cell + 0.5) / FOG_CELLS) * fog_edge(slice + 0.5);
        let clip = frame.fog_prior * vec4<f32>(p, 1.0);
        if (clip.w > 0.0) {
            let uv = vec2<f32>(0.5, -0.5) * clip.xy / clip.w + 0.5;
            let s = fog_slice(length(p - frame.fog_prior_eye.xyz)) - 0.5;
            if (all(uv >= vec2<f32>(0.0)) && all(uv <= vec2<f32>(1.0)) && s > -0.5 && s < FOG_SLICES - 0.5) {
                let k = clamp(floor(s), 0.0, FOG_SLICES - 2.0);
                let old = mix(fog_texel(bloom, post_sampler, uv, k), fog_texel(bloom, post_sampler, uv, k + 1.0), clamp(s - k, 0.0, 1.0));
                out = mix(out, old, frame.fog_grid.w);
            }
        }
    }
    return out;
}

// Sums the slices up to and with this one.
@fragment
fn fs_sum(@builtin(position) pos: vec4<f32>) -> @location(0) vec4<f32> {
    let pixel = floor(pos.xy);
    let tile = floor(pixel / FOG_CELLS);
    let last = i32(tile.y * 8.0 + tile.x);
    let cell = pixel - tile * FOG_CELLS;
    let dir = cell_dir((cell + 0.5) / FOG_CELLS);
    var sum = vec3<f32>(0.0);
    var through = 1.0;
    var near = 0.0;
    for (var s = 0; s <= last; s++) {
        let far = fog_edge(f32(s) + 1.0);
        let c = textureLoad(hdr, vec2<i32>(fog_tile(f32(s)) + cell), 0);
        if (c.a > 1e-6) {
            let step = exp(-c.a * (far - near));
            let d = 0.5 * (near + far);
            var light = c.rgb / c.a;
            // Height fog is under the volumes already. Put what of it is in
            // front of them back.
            if (frame.fog.x > 0.0) { light = mix(light, fog_light(dir), fog_cover(dir, d)); }
            sum += through * (1.0 - step) * light * fog_over(dir, d);
            through *= step;
            if (through < 1e-3) { break; }
        }
        near = far;
    }
    return vec4<f32>(sum, through);
}

@fragment
fn fs_draw(@builtin(position) pos: vec4<f32>) -> @location(0) vec4<f32> {
    let uv = pos.xy * frame.viewport.zw;
    let depth = textureLoad(fog_depth, vec2<i32>(pos.xy), 0);
    let at = frame.inv_proj * vec4<f32>(uv.x * 2.0 - 1.0, 1.0 - uv.y * 2.0, max(depth, 1e-7), 1.0);
    let d = length(at.xyz / at.w);
    // Half a cell of noise hides the slices.
    let fog = fog_until(fog_atlas, post_sampler, uv, d);
    let dir = normalize((vec4<f32>(at.xyz / at.w, 0.0) * frame.view).xyz);
    return vec4<f32>(fog.rgb / fog_over(dir, d), 1.0 - fog.a);
}
