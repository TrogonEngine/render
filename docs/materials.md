# Surface layers and transparency

Use the same parameters on a runtime `gfx.MaterialParams` or the corresponding lower-case JSON fields in a baked material. The direct sun, point and spot shaders use the detailed lobes. Area lights retain their integrated LTC approximation.

- Rough metals keep the light that bounces between microfacets. The renderer scales direct, area and environment reflections by the energy missing from a single GGX bounce, so a white metal reflects as much light when rough as when smooth. There is no setting.
- Wetness darkens diffuse colour and smooths the surface. Clearcoat adds a smooth dielectric layer. Sheen adds a grazing cloth lobe. Set each from 0 to 1.
- `Params.Optics` controls the coat roughness, normalized sheen tint and roughness, rotation of the anisotropy in radians, and the transmitted fraction of a glass material. Zero transmission on a runtime material with a positive glass IOR defaults to full transmission. Set `UseDielectricF0` to supply RGB reflectance at normal incidence. Otherwise opaque dielectrics use 0.04 and glass derives reflectance from its IOR.
- Anisotropy stretches the GGX highlight along the mesh tangent. Negative values exchange axes. The range is −1 to 1.
- `Subsurface` specifies RGB scattering distances in metres. The shader uses `Thickness` to split diffuse energy between the two sides of the surface. An omitted thickness uses 1 mm. Enable `view.Lens.SkinDiffusion` for spatial scattering on opaque and masked surfaces.
- Use alpha blend, `glass_ior` between 1 and 3, a positive thickness in metres and RGB absorption per metre for glass or a water surface. For water try 1.333. The ordered pass refreshes one HDR texture between refractive panes. The view uses up to eight snapshots, then subsequent panes share the final snapshot. Depth rejection uses opaque depth. Nearer opaque obstructions, offscreen rays and zero thickness use environment radiance. Ray shadows attenuate by opacity. Enable `Config.TransparentShadows` for raster coverage with a stable per-texel threshold. `NoCastShadows` opts a material out.

- For clear windows with negligible displacement, set `gfx.MaterialDesc.Features` to `[]string{"THIN_GLASS"}`, use `AlphaBlend` and set `GlassIOR` to 1.52. Use white RGBA for full coverage. The shader reflects the sky or local probe from both faces of a single sheet and blends it over the existing scene without an HDR copy. Roughness blurs the reflection, RGB tints it and alpha scales coverage. Leave thickness, absorption and clearcoat at zero. Set `NoCastShadows` for clear glazing.

Enable **Order-independent transparency** in Studio's GPU pipeline settings or set `Config.OrderIndependentTransparency`. The single-sample RGBA16F accumulator costs eight bytes per allocated pixel. It adds optical depths and combines radiance as a homogeneous mixture, retaining the product of the layers' transmittances. Strongly separated opaque-looking layers can lose depth ordering. Additive lights draw after the mixture. Multiple refractive panes, explicit billboard layers or custom material shaders select the ordered pass for the view. Defocus uses opaque depth.

## Character materials

Start with `appearance.FacialMaterials()` from the characters module.

**Skin.** The skin preset uses scattering distances of 3.5, 1.4 and 0.65 mm
and an 8 mm thickness. With `SkinDiffusion` enabled, a screen-space filter
integrates a two-exponential profile over four rings around each pixel.
The filter compares depth and scattering profiles before sharing light.
Set a channel's distance to zero to keep that channel sharp.

This pass uses up to 16 neighbouring samples within 24 render pixels.
The HDR target stores a four-bit distance per channel in half-octaves
from about 0.09 to 11.3 mm and a two-bit estimate of the diffuse fraction.
Pure highlights and emission stay local. Mixed pixels can soften some
specular detail, and off-screen surfaces cannot contribute.

**Eyes.** `appearance.BuildEye(0.012, 48)` creates three meshes looking along
local +Z. Attach all three to the eye joint. Use the `eye` material for
the sclera, `iris` for the disk and `cornea` for the convex transparent shell.
For a coloured texture from `appearance.Iris`, set the iris base colour
to white and bind the uploaded texture as `Textures.BaseColor`. The iris
shader refracts the viewing direction into the eye and shifts the texture
while keeping the outer ring fixed. `Params.Optics.IrisDepth`
(`optics.iris_depth`) is the recess divided by iris diameter, from 0 to 0.5.
The preset uses 0.18. Zero disables the effect.

**Hair, fur and brows.** Use `groom.Material` with either `groom.Tubes` or
`groom.Cards`. For another mesh, set `Params.Optics.Strand`
(`optics.strand`) and run UV0's U coordinate from root to tip.
The shader recovers the strand direction from the deformed surface,
falling back to the mesh tangent for a degenerate UV gradient. Base
colour controls pigment and roughness broadens the reflection,
transmission and internal reflection lobes. Sun, point and spot lights
use these lobes. Area lights keep the surface approximation.

Use separate lit PBR materials for strands, irises and glass.
Thick hair can [shade itself](ground.md#hair-that-shades-itself).

## Peach fuzz

The shader `gfx.ShaderFuzz` (`"shader": "trogon.fuzz"` in a material file) draws hairs far thinner than a pixel, such as the down on a face. `appearance.Fuzz` in the characters module makes the mesh and the material. The vertex stage makes each hair 1.2 pixels wide and lowers its opacity to what it really covers, so the down neither flickers nor breaks up. Above 0.4 mm a pixel (`gfx.FuzzPixel`) it leaves hairs out, and the others cover their share. Above 8 mm there are none.

The hairs take the sun, lamps, sky, baked light and fog, but cast no shadows and are not in ray tracing. They need alpha blend. 94,000 hairs on a head that fills the picture take 0.5 ms of the GPU on an RTX 3070 Ti at 1920x1080. The shader is built when the first material asks for it.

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

## Thin films

A film a few hundred nanometres thick colours the light it reflects, as on soap bubbles, oil and heated metal. The colour changes with the angle.

| Field of `MaterialOptics` | In a `.material` file, under `optics` | Meaning |
| --- | --- | --- |
| `Film` | `film` | Strength from 0 to 1. Zero turns the film off. |
| `FilmIOR` | `film_ior` | Index of refraction from 1 to 3. Zero is 1.3. |
| `FilmThickness` | `film_thickness` | Nanometres, up to 10,000. The strongest colours lie between 200 and 600. |

It works on opaque, masked and glass materials. For a soap bubble, use the `THIN_GLASS` feature with a glass IOR of 1, so that the film is the whole pane. glTF files bring the film in through `KHR_materials_iridescence`.

To vary the film over the surface, give a surface graph the outputs `film_thickness`, in nanometres, and `film`, the strength. They may come from a texture channel, such as the node `mask_b` for the blue of the occlusion texture, or from noise. glTF's film textures arrive this way. Ray-traced reflections and reference captures show the surface without its film.

## Glints

`SurfaceGraph.Glints` breaks a highlight into the sparkles of single flakes, for metallic paint, snow, glitter or granite.

```go
paint.Surface = &gfx.SurfaceGraph{Triplanar: true, Glints: &gfx.Glints{Density: 6e6, Spread: .06}}
```

| Field | Meaning |
| --- | --- |
| `Density` | Flakes per square unit of the surface's coordinates: square metres with `Triplanar`, otherwise UV times `UVScale` |
| `Size` | Width of one flake seen from close by. Zero is half the distance between two flakes |
| `Spread` | Angle in radians over which a flake reflects a light. Small values make few, strong sparkles. Zero is 0.05 |
| `Colour` | Gives each flake its own hue, from 0 to 1 |

The flakes follow the roughness of the material, and their light adds up to the highlight that the smooth surface has. So the surface keeps its brightness at every distance, and far away it looks smooth. Flakes stay in place on the surface. A graph output `glints` says where they show.

The sun, the moon, point lights and spot lights make sparkles. Area lights, the sky and ray-traced reflections stay smooth. With `Anisotropy`, only the round part of the highlight sparkles. It costs about 0.8 ms at 1920 by 1080 with half of the screen covered and one light; every other light on those pixels adds to it.

## Displacement

`SurfaceGraph.Displacement` moves the surface along its normal by a height map. Unlike `Parallax`, the outline, the shadows and the depth follow.

```go
cobbles.Textures.MetallicRoughness = heightAndRoughness // height in red
cobbles.Surface = &gfx.SurfaceGraph{Displacement: .06, Midlevel: .1}
```

`Displacement` is the distance between black and white in the mesh's own units, before the instance's scale. The height `Midlevel` stays in place. Give the material a normal map as well: it holds the details that are smaller than a triangle. Without one, the light follows the slope of the height map.

WebGPU has no tessellation stage, so a compute pass cuts the mesh into triangles of about six pixels on the screen, at most two texels wide at the finest. Every camera of the frame counts. Edges outside the picture get a quarter of the detail, for shadows. When the relief is under half a pixel, the mesh is drawn as it is. The cuts leave no gaps at hard edges or texture seams.

`Config.DisplacementTriangles` limits the triangles of all displaced surfaces in a frame, one million by default. Each takes about 40 bytes. `Stats().Displacement` counts them. A floor of 9 by 9 metres that fills the picture uses 0.9 million triangles. While the camera moves, it costs about 1.4 ms on the CPU and 0.6 ms on the GPU. A still camera reuses the cut, and then the scene of `go run ./cmd/materials -out captures -scene displacement` takes 0.9 ms more than flat at 1920 by 1080.

The limits:

- It needs Vulkan, DirectX 12 or Metal. Elsewhere, and on skinned, morphed or animated meshes, the surface stays flat.
- The first frame with a mesh reads it back from the GPU, which waits for the GPU once. Draw it once while the level loads.
- It needs plain UVs: no triplanar or stochastic mapping.
- Ray tracing sees the flat mesh at the lowest place of the relief. A stone gets no ray-traced shadow from its neighbour, but a shadow map does give one.
- A scene with a displaced surface packs all its instances again in every frame it draws.
- Physics does not see the relief.

## Rooms behind windows

`SurfaceGraph.Interior` shows rooms behind the windows of a flat facade. The facade is one quad. Each room has walls, furniture, a lamp and perhaps curtains, and moves correctly behind the glass as the eye moves.

```go
house.Surface = &gfx.SurfaceGraph{Interior: &gfx.Interior{
    Size: mgl32.Vec3{3.4, 3, 4.5}, Panes: [2]uint8{2, 2}, Lit: .6, LitByDay: .05, Glow: .5, Curtains: .6}}
```

One unit of UV times `UVScale` is one room, with V downwards. `Size` is the room in metres. Its width and height must match what one unit covers on the mesh, or the depth looks wrong. The mesh needs tangents. The material's own textures and colour cover the wall.

As the sky darkens, lamps go on one by one, from the share `LitByDay` to the share `Lit`. By day, skylight and patches of sun light the rooms. The glass mirrors the sky or the ray-traced street.

`Seed` picks other rooms. For houses that share a material, give their instances colours that differ by 1/64.

The rooms are not in the geometry: lamps inside do not light the street, and a decal lies on the glass. Curved walls need flat facets. The cost is about 0.2 ms at 1920 by 1080.

`go run ./cmd/materials -out captures -scene interior-dusk` draws an example. So do the scenes `glints` and `film`.
