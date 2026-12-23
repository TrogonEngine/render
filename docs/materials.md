# Surface layers and transparency

Use the same parameters on a runtime `gfx.MaterialParams` or the corresponding lower-case JSON fields in a baked material. The direct sun, point and spot shaders use the detailed lobes. Area lights retain their integrated LTC approximation.

- Wetness darkens diffuse colour and smooths the surface. Clearcoat adds a smooth dielectric layer. Sheen adds a grazing cloth lobe. Set each from 0 to 1.
- `Params.Optics` controls the coat roughness, normalized sheen tint and roughness, rotation of the anisotropy in radians, and the transmitted fraction of a glass material. Zero transmission on a runtime material with a positive glass IOR defaults to full transmission. Set `UseDielectricF0` to supply RGB reflectance at normal incidence. Otherwise opaque dielectrics use 0.04 and glass derives reflectance from its IOR.
- Anisotropy stretches the GGX highlight along the mesh tangent. Negative values exchange axes. The range is −1 to 1.
- Subsurface specifies RGB scattering distances in metres. The shader splits diffuse energy between the two sides using a normalized diffusion profile over the slab thickness. An omitted thickness uses 1 mm for this term. The approximation is local to a fragment.
- Use alpha blend, `glass_ior` between 1 and 3, a positive thickness in metres and RGB absorption per metre for glass or a water surface. For water try 1.333. The ordered pass refreshes one HDR texture between refractive panes. The view uses up to eight snapshots, then subsequent panes share the final snapshot. Depth rejection uses opaque depth. Nearer opaque obstructions, offscreen rays and zero thickness use environment radiance. Ray shadows attenuate by opacity. Enable `Config.TransparentShadows` for raster coverage with a stable per-texel threshold. `NoCastShadows` opts a material out.

- For clear windows with negligible displacement, set `gfx.MaterialDesc.Features` to `[]string{"THIN_GLASS"}`, use `AlphaBlend` and set `GlassIOR` to 1.52. Use white RGBA for full coverage. The shader reflects the sky or local probe from both faces of a single sheet and blends it over the existing scene without an HDR copy. Roughness blurs the reflection, RGB tints it and alpha scales coverage. Leave thickness, absorption and clearcoat at zero. Set `NoCastShadows` for clear glazing.

Enable **Order-independent transparency** in Studio's GPU pipeline settings or set `Config.OrderIndependentTransparency`. The single-sample RGBA16F accumulator costs eight bytes per allocated pixel. It adds optical depths and combines radiance as a homogeneous mixture, retaining the product of the layers' transmittances. Strongly separated opaque-looking layers can lose depth ordering. Additive lights draw after the mixture. Multiple refractive panes, explicit billboard layers or custom material shaders select the ordered pass for the view. Defocus uses opaque depth.

## Thin cables

For a rope, power line or string of lights, pass an open centreline and a physical radius to `render.CableMesh`. Batch independent lines that share an appearance in one call. Add points along a bend and at each attachment. The renderer expands the mesh for each eye and computes how much of each pixel the line covers, even when its projected width falls below one pixel.

```go
data, err := render.CableMesh(render.Cable{
    Points: []mgl32.Vec3{{-2, 3, 0}, {0, 2.8, 0}, {2, 3, 0}},
    Radius: 0.008,
})
if err != nil {
    return err
}
mesh, err := r.CreateMesh(data)
if err != nil {
    return err
}
material, err := r.CreateCableMaterial(gfx.MaterialParams{
    BaseColor: mgl32.Vec4{0.08, 0.06, 0.05, 1}, Roughness: 0.68,
})
if err != nil {
    return err
}
packet.Instances = append(packet.Instances, gfx.Instance{
    Mesh: mesh, Material: material, Color: mgl32.Vec4{1, 1, 1, 1},
    Transform: mgl32.Ident4(),
})
```

Create the mesh and material between frames and reuse their IDs. Use uniform scale, leave `MotionID` unset and avoid sharp reversals. The mesh stores tangent, side and radius in the normal and UV channels. Pair it with the cable material only.

Cables receive scene lighting and fog, test against opaque depth and blend their edges. They have open ends and do not write camera depth. Use solid geometry for close views of thick rope or for ray-traced silhouettes.

The raster shadow pass projects the cable radius into each light's map. It distributes partial coverage over adjacent texels using a fixed pattern. A cable casts by default even with `TransparentShadows` off. Changing its transform or instance alpha updates the cached shadows. Stationary cables can reuse them. As with other thin casters, very fine shadows can lose detail on coarse maps.

Set `ReflectInWater: true` on the instance to include the cable in planar ocean captures. The mirror projects the wire independently using the reflected camera and the reflection texture's resolution.

To preserve contrast against bright backgrounds, the main view reads the HDR snapshot shared with refractive glass. If no glass already requires it, this adds a full-view copy and an RGBA16F target at eight bytes per allocated pixel. A batch culled from the direct view can still reflect or cast a shadow without requesting the copy.
