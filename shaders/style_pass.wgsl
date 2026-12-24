// Bind group 2 of the passes that draw a stylised look (camera_style.go).
@group(2) @binding(0) var<uniform> style: CameraStyle;
@group(2) @binding(1) var style_picture: texture_2d<f32>; // the graded picture, encoded for what comes next
@group(2) @binding(2) var style_flow: texture_2d<f32>;    // half its size: xyz structure tensor
@group(2) @binding(3) var style_edges: texture_2d<f32>;   // the scene's size: x line
