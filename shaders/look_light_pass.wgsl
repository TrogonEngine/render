// Bind group 1 of the passes that fill the small textures of a camera look.
@group(1) @binding(0) var<uniform> look: CameraLook;
@group(1) @binding(1) var light_scene: texture_2d<f32>;    // the HDR scene
@group(1) @binding(2) var light_air: texture_2d<f32>;      // the air before it, half size, where look.info.y is 1
@group(1) @binding(3) var light_exposure: texture_2d<f32>; // one texel, in EV
@group(1) @binding(4) var light_from: texture_2d<f32>;     // what an earlier pass drew
@group(1) @binding(5) var light_more: texture_2d<f32>;
@group(1) @binding(6) var light_sampler: sampler;
