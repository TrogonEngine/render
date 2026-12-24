// Bind group 3 of the passes that draw a liquid.
struct LiquidLook {
    lo: vec4<f32>,     // corner of the domain
    hi: vec4<f32>,
    look: vec4<f32>,   // drawn radius, share of a chord that is new liquid, roughness
    absorb: vec4<f32>, // extinction by absorption, and by scattering
    body: vec4<f32>,   // colour of scattered light
};
@group(3) @binding(0) var<uniform> liquid: LiquidLook;
