// Bind group 0 of one step that fills a mip level from another texture.
struct ReduceStep {
    scale: vec4<f32>,  // xy from output pixels to source coordinates, zw a quarter of an output pixel there
    bounds: vec4<f32>, // xy the last coordinates to read, z the source's mip level
};

@group(0) @binding(0) var<uniform> reduce: ReduceStep;
@group(0) @binding(1) var reduce_src: texture_2d<f32>;
@group(0) @binding(2) var reduce_sampler: sampler;
