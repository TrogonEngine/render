// Bind group 0 of the pass that copies the sea into its atlas.
@group(0) @binding(0) var<storage, read> sea_source: array<vec2<u32>>;
