// The built-in particle: a soft disc, or an even card, or the look's
// texture, tinted by the particle's colour.
fn surface(p: Particle) -> Surface {
    let shape = select(mix(soft_disc(p.uv), 1.0, p.card), 1.0, p.textured > 0.5);
    return painted(vec4<f32>(p.color.rgb * p.texel.rgb, p.color.a * p.texel.a * shape));
}
