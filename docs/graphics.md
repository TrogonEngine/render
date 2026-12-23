# Graphics workflow

## Materials

`surfaces.Generate` produces tileable cobble, clay, timber, plaster, brass, slate, linen and enamel. Specify a power-of-two edge from 32 to 2048. A set includes an sRGB colour map, a linear height/roughness/metallic map and tangent normals. Destroy materials before their textures.

```go
set, err := surfaces.Generate(surfaces.Cobble, 512)
if err != nil { return err }
maps, err := set.Upload(r)
if err != nil { return err }
desc := gfx.MaterialDesc{
    Textures: maps,
    Params: gfx.MaterialParams{BaseColor: mgl32.Vec4{1, 1, 1, 1}, Roughness: 1, Metallic: 1},
    Surface: &gfx.SurfaceGraph{Parallax: .025, Detail: .2},
}
```

Pass the descriptor to `CreateMaterial`. Use `Triplanar` for meshes with stretched UVs, `Stochastic` for randomised texture offsets, or `Parallax` for relief on a UV-mapped surface. Parallax and triplanar are mutually exclusive. Detail reuses the normal map at seven times the frequency. Avoid changing UV projection on alpha cutouts so that their shadow silhouettes stay consistent.

A surface graph accepts up to 128 nodes. Inputs and outputs are one-based. In the runtime form, inputs precede their consumers. Studio and the baker order the authored graph and fold constant expressions. Spatial nodes can sample UVs, position, slope, facing, colour, material maps or masks. Use them to drive RGB, roughness, metallic, wetness, sheen, anisotropy, clearcoat or emission. Opacity and the depth pass retain their ordinary material inputs. The shader cache keys programs by compiled source. Use uniforms for frequently changing values.

For stylized shading, set `ToonSteps` to 5 and try `Outline` at 0.2. The latter darkens grazing angles inside the silhouette. It does not expand the mesh or trace edges between objects. For a line around an object, use [outlines](outlines-and-debug-lines.md).

For projected marks, select decals with `Renderer.SetSurfaceDecals` and assign `gfx.Decal.Region` in normalised UV coordinates. The rectangle is origin followed by extent. All selected materials share the same atlas textures and can vary their material factors. Leave gutters between atlas entries. Built-in PBR and surface graph receivers accept decals after skinning and morph deformation, before lighting.

## Stone paths

`surfaces.Paving` builds one indexed mesh from convex four-sided stones. Use metres, list the corners clockwise in XZ, and leave narrow gaps for the joints. Place a mortar surface at the mesh's local Y = 0. The mesh has no underside.

```go
stones := []surfaces.Paver{
    {
        Corners: [4]mgl32.Vec2{{0, 0}, {0, .4}, {.31, .4}, {.30, .01}},
        Rise: .008, Bevel: .006, Color: mgl32.Vec3{.8, .74, .65},
    },
}
path, err := surfaces.Paving("limestone", stones)
```

The primary UVs follow X and Z, offset by each stone's `UVOffset`. One unit covers one metre before the material's UV scaling. Apply a repeating stone material with a linear vertex tint. The distant level reduces each bevelled stone from ten triangles to two and preserves the original footprint. Divide long paths into sections so the renderer can choose a level for each section independently.

## Weather exposure

In Studio, open a PBR material and cycle the surface socket to **Weather exposure**. Connect a parameter from zero (sheltered) to one (fully exposed), or select a spatial node such as `mask_g` for the green channel of the occlusion map. Unconnected surfaces default to full exposure. Cycle the button beside **Rotate light** through **Dry**, **Rain** and **Snow**. The preview setting stays out of the saved asset.

In a `gfx.SurfaceGraph`, connect the `weather_exposure` output. It masks environmental wetness, puddles, ripple normals and snow while retaining the material's authored wetness. [Water and weather](coast.md) covers overhead shelter for falling drops.

## Recessed displays

`render.RecessedDisplay(width, height, depth, eyeDistance)` builds an open-front mesh centred at the origin, facing +Z. The four dimensions are in metres. Use an ordinary UV material with a front-on image. From (0, 0, eyeDistance) the projected walls join into the original picture. From an angle the recess has visible depth. Place props inside the opening between Z = −depth and Z = 0, with a separate glass panel in front. The image represents a shallow background and looks stretched from extreme side angles.

## Light and atmosphere

- `surfaces.LightingPresets()` returns overcast, noon, sunset, blue hour and lamplight. Assign the chosen sun and environment to the frame packet.
- Enable `Environment.AO.Horizon` to estimate horizon occlusion and bend the direction used by diffuse ambient lighting. Screen-space visibility is limited to geometry in the view. See [lighting](lighting.md) for local light profiles and fog.
- `surfaces.Inspect` checks indexed mesh normals, degenerate triangles, UV orientation and texel density. A mirrored UV island can be intentional.
- `surfaces.BakeLightmap` samples a caller-provided irradiance function over non-overlapping UV1 charts. Return linear diffuse radiance and a dominant direction towards the light in the same coordinate system as the shaded normal. Use static geometry and transform samples into world space for a world-space light query. The baker rasterizes and packs the samples. The application supplies lighting and visibility.
- Upload `Energy` and `Direction` and call `surfaces.BindLightmap` on the material. It reserves emissive and occlusion textures for the RGBM energy (peak 8) and dominant direction. Use unmodified UVs. Keep chart padding for the one-texel dilation.
- `gfx.Lens.SkinDiffusion` enables a depth-aware RGB filter for opaque materials with subsurface distances. See [materials](materials.md) for the base scattering and refraction settings.

## Props and characters

`surfaces.Brush.Scatter` distributes instances over a disk with seeded yaw and scale. The ground callback can reject placements. Save the brush, the source asset and the seed. `surfaces.AppendGrass` adds a patch to a frame with a bend around nearby feet. Model roots at local Y zero.

For plants that should rebound after a character steps away, keep one `surfaces.StemBend` per root. Advance it once per simulation tick with XZ positions in metres. Filter out actors on other floors. Pass an empty slice when everyone leaves. Apply the result to a copy of each spray's original transform at draw time. Give each moving part its own persistent `MotionID`.

```go
// Each simulation tick, including ticks without contact.
stem.Step(dt, rootXZ, nearbyFeet, 0.8)

// Each frame, with a maximum tilt of 0.7 radians.
spray := original
spray.Transform = stem.Transform(original.Transform, 0.7)
packet.Instances = append(packet.Instances, spray)
```

The strongest nearby contact drives the stem. This approximates a flexible plant with a single pivot. It does not simulate collisions between individual leaves.

The characters module supplies `appearance.FacialMaterials`, a separate cornea shell material, an iris texture generator and `Pose.Wrinkles`. The wrinkle layers encode expression normals in linear RGB and affected regions in alpha. Reuse precomputed combinations for common expressions. `Wear.Apply` uses packed linear R/G/B/A channels for occlusion, dirt, damage and moisture. Use it on a plain PBR descriptor.

`appearance.Forces.Capsules` adds bone-aligned collisions to secondary cloth and hair motion. Endpoints are in attachment space. The animation package's `NewMatcher` accepts sampled velocities, ankle positions and two future root offsets. Call `Match` at decision ticks, advance the chosen clip with `Clock.Advance` and solve contacts with `Footing`. The caller supplies the sampled clips and a ground cast.

## 2D

Assign `scene2d.Sprite.Art.Texture` and optionally a linear `Art.Normal` with the same sheet layout. Set `Columns` and `Rows`, then call `Art.Animate(seconds, fps, frameCount, loop)`. Set sprite light response above zero and use `Pass.Show` with a lighting setup. Point lights, raised sprite boxes and polygon edges use growable storage. Bounding trees let fragments skip groups outside the light or shadow ray. Device storage limits apply.

Use `Scene.Pose` for rigid cutouts, with parents before children and a parent of −1 on roots. Sprite −1 makes a joint without artwork. Angles are clockwise radians. Picking uses rotated bounds including transparent texels. Set `Scene.Scroll` in world units and each sprite's `Parallax` from 0 for a stationary layer to 1 for full movement. `Scene.Grade` adjusts exposure, contrast and saturation before sprite blending.

## Relief and layered finishes

`SurfaceGraph.Parallax` enables parallax occlusion mapping. The shader searches 8 to 32 layers depending on view angle and refines the first crossing with four bisections. Packed red is height, with 1 at the top.

For real silhouette changes, use a sufficiently subdivided rigid mesh with UV0, normals and tangents. This example paints brass over clay. The mask has one byte per texel, with 255 for solid brass. The two sets must have the same square dimensions.

```go
mixed, err := clay.Blend(surfaces.Layer{
    Finish: brass, Mask: mask, HeightBias: .6, Transition: .3,
})
if err != nil { return err }
raised, err := mixed.Displace(original, .035, .5)
if err != nil { return err }
mesh, err := r.CreateMesh(&raised)
if err != nil { return err }
```

Upload the mixed texture set separately with `mixed.Upload(r)`. Layers composite in order. Colour blends in linear light, roughness blends in squared space, and each layer renormalizes the tangent normal. A height difference influences partially painted texels. The endpoints remain exact. Displacement uses repeating UV0 and moves existing vertices by `(height - midpoint) * scale` metres. It rebuilds normals and orthogonalizes tangents. Generate meshlets and LODs afterward. Physics collision geometry must be updated separately.

## Seasonal foliage

Keep one `surfaces.Plant` per rooted grass tuft or leaf spray. Initialize `Rest` with a coloured instance, assign a distinct `Seed` for each spray and retain a stable motion ID. Supply each actor's XZ sweep over the last tick, filtered by floor. Call `Step` even when the actor list is empty so the spring can recover.

```go
plant.Step(dt, []surfaces.Sweep{{From: previousXZ, To: currentXZ, Radius: .5}})
plant.Append(packet, yearFraction, .7)
```

The last argument is the maximum bend angle in radians. The annual cycle starts in spring. Individual sprays emerge, turn amber and drop at seeded times. Draw trunks separately. Set `Evergreen` to retain foliage through winter.

See [local simulation](simulation.md) for storm cells, runoff, caustics and volumetric fire.
