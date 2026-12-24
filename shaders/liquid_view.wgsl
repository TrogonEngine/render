// Shared by the passes that draw a liquid in screen space (van der Laan et
// al. 2009, Screen Space Fluid Rendering with Curvature Flow).
const LIQUID_NEAR: f32 = 0.04;

// The part of the picture that the domain covers.
fn liquid_rect(i: u32) -> vec4<f32> {
    var lo = vec2<f32>(1.0);
    var hi = vec2<f32>(-1.0);
    for (var k = 0u; k < 8u; k++) {
        let corner = vec3<f32>(vec3<u32>(k & 1u, (k >> 1u) & 1u, k >> 2u));
        let c = frame.view_proj * vec4<f32>(mix(liquid.lo.xyz - liquid.look.x, liquid.hi.xyz + liquid.look.x, corner), 1.0);
        if (c.w < 0.01) {
            lo = vec2<f32>(-1.0);
            hi = vec2<f32>(1.0);
            break;
        }
        lo = min(lo, c.xy / c.w);
        hi = max(hi, c.xy / c.w);
    }
    var p = array<vec2<f32>, 6>(vec2<f32>(0.0, 0.0), vec2<f32>(1.0, 0.0), vec2<f32>(1.0, 1.0), vec2<f32>(0.0, 0.0), vec2<f32>(1.0, 1.0), vec2<f32>(0.0, 1.0));
    return vec4<f32>(mix(max(lo, vec2<f32>(-1.0)), min(hi, vec2<f32>(1.0)), p[i]), 0.5, 1.0);
}

// The point on the ray of a pixel one metre along the view, in view space.
fn liquid_ray(pixel: vec2<f32>) -> vec3<f32> {
    let uv = pixel * frame.viewport.zw;
    let q = frame.inv_proj * vec4<f32>(uv.x * 2.0 - 1.0, 1.0 - uv.y * 2.0, 0.5, 1.0);
    return q.xyz / -q.z;
}

// The distance along the view of a scene depth.
fn liquid_away(pixel: vec2<i32>, d: f32) -> f32 {
    if (d <= 0.0) { return 1e6; }
    let uv = (vec2<f32>(pixel) + 0.5) * frame.viewport.zw;
    let q = frame.inv_proj * vec4<f32>(uv.x * 2.0 - 1.0, 1.0 - uv.y * 2.0, d, 1.0);
    return -q.z / q.w;
}
