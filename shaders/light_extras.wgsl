// The lighting few scenes need, compiled only into the variant that
// light_extras.go picks.

// The light channels the surface is not in. The fragment shader sets it;
// what has no channels of its own (particles, decals, water) is in all.
var<private> surface_unshared: u32 = 0u;

// Two channel masks, given as the channels each leaves out, meet unless
// together they leave out all eight.
fn shares_channel(unshared: u32) -> bool {
    return ((unshared | surface_unshared) & 255u) != 255u;
}

// encodeLight adds the channels a light leaves out to its type as a
// fraction in 1/1024ths, too small to change the type other shaders read.
fn light_unshared(k: u32) -> u32 {
    return u32(fract(lights[k].direction_type.w * 4.0) * 256.0);
}

fn sun_channel() -> f32 {
    return select(0.0, 1.0, shares_channel(frame.light_extra.y));
}
