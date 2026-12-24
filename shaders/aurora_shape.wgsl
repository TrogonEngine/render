// The curtains of an aurora in plan (god3.aurora_shape). A column of the
// picture is a place along them, finest near the camera, and a channel a
// curtain. By row: how far poleward it hangs, how bright it is, its fine
// rays, and how far its lower edge is lifted. All in kilometres.
#include "aurora_pass.wgsl"
#include "fullscreen.wgsl"

@vertex
fn vs_main(@builtin(vertex_index) i: u32) -> @builtin(position) vec4<f32> {
    return fullscreen(i, 0.0);
}

fn wave(x: f32, size: f32, phase: f32, width: f32) -> f32 {
    // Waves that the picture cannot hold are left out.
    return sin(x / size + phase) * (1.0 - smoothstep(0.3, 1.2, width / size));
}

fn lattice(i: f32, seed: f32) -> f32 {
    return fract(sin((i % 8192.0) * 12.9898 + seed * 78.233) * 43758.547);
}

fn strands(x: f32, seed: f32, size: f32, width: f32) -> f32 {
    let q = x / size + 4096.0;
    let i = floor(q);
    let f = fract(q);
    let n = mix(lattice(i, seed), lattice(i + 1.0, seed), f * f * (3.0 - 2.0 * f));
    return mix(n, 0.5, smoothstep(0.4, 1.5, width / size));
}

@fragment
fn fs_main(@builtin(position) pos: vec4<f32>) -> @location(0) vec4<f32> {
    let c = pos.x / 2048.0 * 2.0 - 1.0;
    let away = 1.0 - abs(c);
    let x = 400.0 * c / away;
    let width = 400.0 / 1024.0 / (away * away);
    let t = aurora.pole.w;
    let row = i32(pos.y);
    var out = vec4<f32>(0.0);
    for (var i = 0; i < 4; i++) {
        let s = f32(i) * 2.399 + 0.7;
        switch row {
            case 0: {
                let bend = wave(x, 61.0, 0.021 * t + 2.0 * s, width);
                out[i] = 34.0 * wave(x, 118.0, 0.017 * t + s, width) + 15.0 * wave(x, 37.0, -0.043 * t + 3.0 * s + 1.7 * bend, width)
                    + 5.5 * wave(x, 12.3, 0.11 * t + 5.0 * s + 1.9 * bend + 1.3 * wave(x, 31.0, 0.05 * t, width), width)
                    + 1.3 * wave(x, 3.9, -0.23 * t + s + 2.0 * bend, width);
            }
            case 1: {
                let slow = 0.5 + 0.5 * wave(x, 83.0, 0.037 * t + 1.7 * s, width) * wave(x, 47.0, -0.029 * t + 4.1 * s, width);
                let surge = max(0.0, wave(x, 29.0, 0.31 * t + 2.3 * s, width));
                out[i] = (0.05 + 1.3 * smoothstep(0.2, 0.85, slow)) * (1.0 + 0.45 * surge * surge) * (0.86 + 0.14 * sin(0.9 * t + s));
            }
            case 2: {
                let n = 0.55 * strands(x + 0.8 * t, s, 5.3, width) + 0.33 * strands(x + 1.1 * t, s + 1.0, 1.9, width) + 0.12 * strands(x + 0.6 * t, s + 2.0, 0.8, width);
                out[i] = smoothstep(0.2, 0.8, n);
            }
            default: {
                out[i] = 9.0 * wave(x, 71.0, 0.02 * t + 3.3 * s, width) + 3.0 * wave(x, 9.0, 0.09 * t + s, width);
            }
        }
    }
    return out;
}
