// Bind group 3 of the decal pass: the depth the decals are projected on.
@group(3) @binding(0) var decal_depth: texture_depth_2d;
// The visible surfaces allowed to receive restricted decals. When no
// filter is active the binding aliases decal_depth and is never sampled.
@group(3) @binding(1) var receiver_depth: texture_depth_2d;
