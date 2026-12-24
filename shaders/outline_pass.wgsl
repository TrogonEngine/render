// Bind group 1 of the outline pass.

// What one view's outlines cover.
struct OutlineView {
    rect: vec4<f32>,  // output pixels an outline can reach: min and max
    range: vec4<u32>, // first outlined instance, how many follow, search radius in pixels
};

// One outline's look.
struct OutlineStyle {
    color: vec4<f32>, // linear RGB and opacity
    shape: vec4<f32>, // x width in pixels, y opacity where the scene covers the object
};

@group(1) @binding(0) var outline_ids: texture_2d<f32>; // packed instance index + 1, 0 for none
@group(1) @binding(1) var outline_depth: texture_depth_2d; // of the outlined objects alone
@group(1) @binding(2) var outline_scene: texture_depth_2d;
@group(1) @binding(3) var<uniform> outline_view: OutlineView;
@group(1) @binding(4) var<storage, read> outline_groups: array<u32>; // style index + 1 per instance of the range
@group(1) @binding(5) var<storage, read> outline_styles: array<OutlineStyle>;
