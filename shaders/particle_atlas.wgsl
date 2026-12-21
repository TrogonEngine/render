// The frames of a particle look's atlas, for the 3D and the 2D particles
// alike.

// particle_frames picks the frames a particle shows: grid holds the atlas's
// columns and rows, how many frames play and how many per second (0: over
// its life), flags 1 loop, 2 blend, 4 a random first frame, and life its
// age, seconds and seed. It returns the top-left corners of this frame and
// the next in xy and zw, and sets size to a frame's size and how much of
// the next shows.
fn particle_frames(grid: vec4<f32>, flags: u32, life: vec3<f32>, size: ptr<function, vec3<f32>>) -> vec4<f32> {
    let cols = max(grid.x, 1.0);
    let count = max(grid.z, 1.0);
    var t = life.x * count;
    if (grid.w > 0.0) {
        t = life.y * grid.w;
    }
    if ((flags & 4u) != 0u) {
        t = t + floor(life.z * count);
    }
    let loops = (flags & 1u) != 0u || (grid.w <= 0.0 && (flags & 4u) != 0u);
    if (loops) {
        t = t - floor(t / count) * count;
    } else {
        t = clamp(t, 0.0, count - 1.0);
    }
    let first = floor(t);
    var next = first + 1.0;
    if (next >= count) {
        next = select(first, 0.0, loops);
    }
    let s = vec2<f32>(1.0 / cols, 1.0 / max(grid.y, 1.0));
    let a = vec2<f32>(first - floor(first / cols) * cols, floor(first / cols));
    let b = vec2<f32>(next - floor(next / cols) * cols, floor(next / cols));
    *size = vec3<f32>(s, select(0.0, t - first, (flags & 2u) != 0u));
    return vec4<f32>(a * s, b * s);
}

// particle_lod is the mip level that shows a frame of size (in the
// texture's coordinates) of a texture of dims texels over a quad whose half
// axes are pixels long: what the slopes of a GPU would pick on a flat quad,
// without them, so the fragment shader samples without derivatives.
fn particle_lod(dims: vec2<f32>, size: vec2<f32>, pixels: vec2<f32>) -> f32 {
    let texels = dims * size * 0.5 / max(pixels, vec2<f32>(1e-6));
    return log2(max(max(texels.x, texels.y), 1e-6));
}
