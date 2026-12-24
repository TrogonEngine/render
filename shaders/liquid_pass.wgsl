// Bind group 2 of the passes that draw a liquid.
@group(2) @binding(0) var liquid_depth: texture_depth_2d; // LIQUID_NEAR over the distance along the view, 0 for none
@group(2) @binding(1) var liquid_thick: texture_2d<f32>;  // metres of liquid, and of foam
@group(2) @binding(2) var liquid_scene: texture_2d<f32>;  // colour, depth
