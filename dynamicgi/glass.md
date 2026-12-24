# Nested glass in probe lighting

Use closed, outward-wound meshes with `gfx.AlphaBlend` and a `GlassIOR`
between 1 and 3. Give the front and back faces of each volume the same
material. Set the combined instance, base and texture alpha to one for
continuous glass. Lower alpha represents holes in the interface. Start with
white base color because transmission multiplies the tint at every crossing.

For a glass solid containing a second medium, give the inner volume its own
outward-wound boundary. Keep the two surfaces separate. The enclosing
material resumes at the inner volume's far face. For an air bubble use
`GlassIOR: 1`. Use five or more hits to cross two nested volumes and sample
a receiver. Every reflection also consumes a hit.

Set the medium properties by material handle when assembling the scene.

```go
src.Specular = true
src.Absorption = map[gfx.MaterialID]mgl32.Vec3{
    glassID: {math.Ln2, 0, 0},
    innerID: {0, math.Ln2, 0},
}
```

Each channel follows Beer–Lambert attenuation, `exp(-coefficient * distance)`.
In this example the outer glass halves red light per world unit travelled.
Only green attenuates in the inner medium. Missing entries have zero
absorption. An edit to any active coefficient schedules another probe sweep.
Coefficients must be finite and nonnegative.

Both CPU and GPU track the medium stack while tracing a ray. Snell refraction
and Fresnel sampling use the indices on both sides of the interface. A
reflected ray stays in its incident medium even at total internal reflection.
Only covered transmissions change media.

Place probes outside nested geometry. When a ray's first hit is an exit, the
tracer can infer one enclosing medium from that face. It cannot infer an
arbitrary stack of enclosing objects at the origin. Intersecting solids
without a consistent nesting order are unsupported. Shadow rays still use
alpha coverage. This model affects indirect irradiance and leaves camera
reflections and direct shadows to their own passes.

Run `go test -run 'Glass' ./dynamicgi` in the render module for the analytic
tests. Set `GOD3_GFX_BACKEND=vulkan` to compare all probe coefficients on
Vulkan before and after an absorption edit.
