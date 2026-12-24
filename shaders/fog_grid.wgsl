// The grid of the fog volumes: 160 by 90 cells over the view and 64 slices
// that grow with the distance from the camera, side by side in one texture.
// After B. Wronski, "Volumetric Fog", SIGGRAPH 2014. Include frame.wgsl
// first.
const FOG_CELLS = vec2<f32>(160.0, 90.0);
const FOG_SLICES = 64.0;
const FOG_ATLAS = vec2<f32>(1280.0, 720.0);

// The distance of the near edge of slice s, which may be between two.
fn fog_edge(s: f32) -> f32 {
    return select(frame.fog_grid.x * exp((s - 1.0) / frame.fog_grid.y), frame.fog_grid.x * s, s < 1.0);
}

fn fog_slice(d: f32) -> f32 {
    if (d < frame.fog_grid.x) { return d / frame.fog_grid.x; }
    return min(1.0 + log(d / frame.fog_grid.x) * frame.fog_grid.y, FOG_SLICES);
}

fn fog_tile(slice: f32) -> vec2<f32> {
    return vec2<f32>(slice % 8.0, floor(slice / 8.0)) * FOG_CELLS;
}

// The atlas at uv of the view and a slice, smooth across the view.
fn fog_texel(atlas: texture_2d<f32>, smp: sampler, uv: vec2<f32>, slice: f32) -> vec4<f32> {
    let at = fog_tile(slice) + clamp(uv * FOG_CELLS, vec2<f32>(0.5), FOG_CELLS - 0.5);
    return textureSampleLevel(atlas, smp, at / FOG_ATLAS, 0.0);
}

// The light the volumes add between the camera and distance d, and the
// share of what is behind them that they let through.
fn fog_until(atlas: texture_2d<f32>, smp: sampler, uv: vec2<f32>, d: f32) -> vec4<f32> {
    let s = fog_slice(d);
    let k = floor(s);
    var near = vec4<f32>(0.0, 0.0, 0.0, 1.0);
    if (k >= 1.0) { near = fog_texel(atlas, smp, uv, k - 1.0); }
    if (k >= FOG_SLICES) { return near; }
    return mix(near, fog_texel(atlas, smp, uv, k), s - k);
}

// The share of light the frame's other fog lets through to distance d, by
// its mean density. It is laid over the picture later, by the distance of
// what is behind, so what a volume adds is divided by that.
fn fog_over(dir: vec3<f32>, d: f32) -> f32 {
    let far = min(d, frame.fog_layer.w);
    let start = frame.fog_layer.z;
    if (frame.air_color.w <= 0.0 || far <= start) { return 1.0; }
    let k = frame.fog_layer.y;
    let y0 = (frame.camera_pos.y - frame.fog_layer.x + dir.y * start) * k;
    let y1 = (frame.camera_pos.y - frame.fog_layer.x + dir.y * far) * k;
    let low = min(y0, y1);
    let high = max(y0, y1);
    var mean = 1.0;
    if (high > 0.0) {
        let above = high - max(0.0, low);
        if (above < 0.001) {
            mean = exp(-max(0.0, 0.5 * (low + high)));
        } else {
            mean = (max(0.0, -low) + exp(-max(0.0, low)) * (1.0 - exp(-above))) / (high - low);
        }
    }
    return exp(-min(frame.air_color.w * mean * (far - start), 5.0));
}
