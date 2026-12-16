// The built-in particle: a soft disc, or an even card.
fn surface(p: Particle) -> Surface {
    return painted(vec4<f32>(p.color.rgb, p.color.a * mix(soft_disc(p.uv), 1.0, p.card)));
}
