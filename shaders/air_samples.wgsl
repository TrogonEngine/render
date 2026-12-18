// Scene attachments preserved until tone mapping. Only the native 4x
// pipeline needs this group.
@group(2) @binding(0) var air_depth: texture_depth_multisampled_2d;
@group(2) @binding(1) var air_color: texture_multisampled_2d<f32>;
