# Outdoor lighting, wind, clouds and oceans

## Outdoor atmosphere

For the air of a real planet, painted clouds, fog volumes, lightning, rainbows and aurora, see [physical sky and weather](docs/sky.md).

The renderer draws the sky, applies aerial perspective at opaque depth, and integrates mist and cloud scattering before tone mapping. A scene can use the built-in profile with ordinary materials. It needs no sky mesh or game shader. All effects are opt-in.

Create a profile once and select the cloud base in world metres.

```go
weather := render.HumidAtmosphere(950)
```

After resetting each packet, set the sun and prevailing wind before applying the profile.

```go
p.Sun = gfx.DirectionalLight{
    Direction: mgl32.Vec3{-.16, -.22, 1}, Color: mgl32.Vec3{1, 1, 1},
    Ambient: .2, Shadows: true, ShadowDistance: 100,
}
p.Environment.Wind = gfx.Wind{
    Velocity: mgl32.Vec2{-6, -3}, Seconds: float32(seconds),
}
weather.Apply(&p.Environment, render.AtmosphereFrame{
    Origin: [2]float64{originX, originZ}, GroundHeight: ground,
    Seconds: seconds,
})
```

`Origin` is the world XZ coordinate of the packet origin. Use zero for a fixed world. The renderer computes drift from elapsed seconds and wraps both axes in double precision before uploading offsets. Wind moves the cloud layer at full speed and the mist at `FogDrift` times that speed. By default the fog base follows `GroundHeight`. Clouds stay at their authored world height.

For a shore, use `weather := render.CoastalAtmosphere(waterLevel, cloudBase)` with both elevations in world metres. This sets `WorldFogHeight` and places the mist base 1.6 metres above the water. Changes in ground height leave the layer in place. Distance haze begins at 68 metres. The coastal profile uses up to 18 mist samples per ray.

Set `AtmosphereFrame.NoFog`, `NoHaze` and `NoClouds` independently. The cloud switch also removes the thin overhead layer. Set `weather.Daylight.Haze = 0` to remove distance haze. `Start` leaves the foreground clear and `Distance` blends the far edge of a streamed landscape into the sunlit horizon. A zero distance keeps exponential extinction without a forced fade. A positive `SunRadius` in radians adds a solar disc to a procedural sky. Baked IBL keeps its own sky. The diffuse lighting capture uses the stable sky gradient so drifting clouds do not trigger cubemap recapture.

The profile replaces only `Sky`, `Daylight`, `Fog` and `Clouds`. Applying a zero profile clears those fields. You can also set them directly.

## Frame settings

Set lighting on the frame packet before rendering. These examples use metres and linear colours.

```go
p.Environment.AO = gfx.AmbientOcclusion{Radius: 1.18, Strength: 1.47, Bias: .034}
p.Environment.Fog = gfx.VolumetricFog{
    Color: mgl32.Vec3{.083, .213, .235}, Density: .009,
    BaseHeight: ground + 10, Falloff: .052, Start: 5, Distance: 165,
    Sun: .044, Anisotropy: .58, Steps: 14,
    NoiseScale: .032, Variation: .86, Offset: windOffset,
}
```

Screen-space ambient occlusion samples depth around each visible surface. Radius sets the reach in world units, strength scales the darkening up to 4, and bias helps prevent a surface shadowing itself. Zero values use 0.6, 1 and 0.03 respectively. Use `NoAO` to disable it. The Low preset skips SSAO. Ray tracing uses a separate lighting resolve. Sun contact shadows have a separate switch.

By default, a sample that projects outside the viewport adds no occlusion. For enclosed interiors, set `p.Environment.AO.ClampToEdge = true` to continue the depth of the nearest wall or floor to the edge of the sampling kernel. The room and baked lighting examples use this setting. Leave it off for open views where a foreground object could darken the edge of the sky.

Built-in lit materials already sample occlusion. Custom material programs that include `frame.wgsl` and `lit_pass.wgsl` can include `screen_shadows.wgsl` and multiply indirect diffuse light by `screen_shadows(in.clip.xy).x` in the fragment stage. The second channel is sun contact visibility. The helper returns full visibility when the pass is inactive. The PBR include already imports it.

Fog integrates from Start to the nearer of scene depth and Distance before tone mapping and HUD compositing. Density gives extinction at and below BaseHeight. Falloff thins the medium above that height. Positive anisotropy brightens mist when looking towards the sun. Active sun shadow cascades attenuate direct scattering. For moving mist, add wind displacement to the packet origin in Offset. NoiseScale controls spatial frequency and Variation controls density contrast.

Set Density to zero to skip the march. The defaults are 12 steps and a 200-unit limit. Steps are clamped to 1–48. This is a maximum budget. Short rays use fewer samples. The march integrates the height profile across each segment and filters fine noise as sample spacing grows. Smooth fog without directional shadowing or ground bounce uses an analytic integral of the height profile, independent of step count. The pass uses opaque depth, so transparent layers share the fog depth behind them.

### Sun shafts and reduced resolution

Set the extra scattering colours on the profile before calling `Apply`. Both colours default to zero. Resolution is a separate per-frame option.

```go
weather.Fog.SunShafts = mgl32.Vec3{4.9, 2.98, 1.28}
weather.Fog.GroundBounce = mgl32.Vec3{.075, .17, .095}
weather.Fog.Steps = 24
p.Environment.HalfResolutionAtmosphere = true
```

Sun shafts concentrate samples near the camera. Each segment checks the sun shadow maps, estimates extinction towards the sun through the smooth density profile, and fades the added light towards the last cascade. The strongest beams appear when looking towards the sun through gaps between casters. They require active sun shadows and fog. The ray-traced lighting path replaces the shadow maps, so it disables this enhancement. Ground bounce adds a diffuse tint that falls off with height above the fog base. It approximates reflected light without tracing a secondary ray or sampling terrain colours.

The optional half-resolution pass integrates fog and clouds at half the scene width and height, rounded up. Each view allocates a floating-point buffer on demand. Reconstruction weights four samples by the opaque depth difference. Thin geometry with no suitable sample gets its own integration. Full resolution remains the default. The extra buffer and resolve can outweigh the savings in clear scenes or along dense cutout edges.

### Fog at silhouettes

Set `render.Config{AntiAliasing: render.AAQuality, SampleCoverage: true, SampleAtmosphere: true}` for foliage at native resolution. The options are independent. `SampleCoverage` decides which samples a cutout or fading mesh covers. `SampleAtmosphere` uses the resulting depths and colours to integrate fog, clouds and distance haze. It also works on opaque silhouettes with `AAMSAA4x`.

The tone mapper reads the four scene depths. For a spread of up to 2.5% of the largest reverse-Z value, it uses one layer at the average depth. Otherwise it splits the samples at the midpoint and estimates foreground and background separately. Each layer uses the half-resolution fog buffer when a suitable ray exists. Where the depths disagree, the shader traces the missing layer directly. Foreground colours correct the transmission of the resolved pixel before tone mapping.

This adds no render target or pass. Reading the multisampled attachments uses bandwidth and a complex edge can need two integrations. Three or more overlapping depths are approximated by two layers. Bloom and lens filtering still operate on the resolved colour. Ambient occlusion, picking and shadows retain their original depth inputs. Single-sample modes and non-native scene scales use the ordinary atmosphere path.

For large single-camera views, `render.Config{SeparateShadowCasters: true}` separates offscreen rigid shadow casters into their own batches. They still draw in the light frusta. Shared cameras and probes keep the full set.

### Filtering moving mist

Set `Config.TemporalAtmosphere` to `true` to reduce grain in half-resolution fog and clouds. Each view reuses samples from earlier frames, independently of scene anti-aliasing. Set `Lens.Cut` on the first frame after a camera cut to discard the previous view’s history.

During a day cycle, the filter gradually reduces reuse as the sun turns or the medium changes. A sudden change in sunlight, a large density jump or switching sun shafts on or off clears the history. A rotating spotlight can still move through fog without resetting the whole view. The filter compares the incoming light and transmission at each pixel before clamping the previous sample to the current neighbourhood. This lets the beam leave a patch of mist without leaving a bright trail.

## Wind and foliage

Set the field on each frame packet. One field supports up to four finite corridors. The example sends a gust through a valley extending down the negative Z axis.

```go
p.Environment.Wind = gfx.Wind{
    Velocity: mgl32.Vec2{-5.9, -2.8}, Gust: .93, Seconds: elapsed,
    Offset: mgl32.Vec2{originX, originZ},
}
p.Environment.Wind.Tunnels[0] = gfx.WindTunnel{
    Start: mgl32.Vec2{0, 16}, End: mgl32.Vec2{0, -96},
    Radius: 26, Speed: 6.4,
}
trunkDesc.Wind = gfx.WindBend{Bend: .54}
crownDesc.Wind = gfx.WindBend{Sway: .5, Flutter: .53}
fernDesc.Wind = gfx.WindBend{Flutter: .28}
```

Use metres for displacements, metres per second for velocities and a gust amount from zero to one. WindTunnel adds flow along the segment. It tapers smoothly to zero at the specified radius in XZ. Corridors can overlap. These are authored air currents. The engine does not compute airflow from terrain or obstacles.

Bend uses the square of local Y clamped to 0–1, so model the trunk with its base at zero and its top at one. Sway moves a separate crown with its trunk. Flutter uses UV.y, from zero at the attachment to one at the tip. Set the material fields before creation. All default to zero. Use the shared `world_position` and `clip_position` helpers in custom materials. Raster colour, depth, picking and shadow maps evaluate the same offsets. The renderer expands rigid bounds and skips meshlet culling for bending meshes. Ray-traced geometry and collision remain in their rest pose.

For cutout foliage call `render.PreserveAlphaCoverage(texture, cutoff)` on the RGBA8 mip chain before uploading it. This adjusts the lower-resolution alpha values in place to keep leaves visible at distance. Use the same threshold in the masked material. To retain distance levels under shadow lighting, see [shadow-casting cells](OBJECTS.md#streamed-cells-and-distant-detail).

Custom material programs can include `foliage.wgsl` after `screen_shadows.wgsl`. Pass the normalised world normal and pixel position to `canopy_visibility(world, normal, pixel)`. The returned pair holds ambient visibility and sunlight visibility with contact shadows. The sun filter blends across cascades and fades at the shadow limit. Pass this pair to `foliage_light(normal, toEye, visibility, ambient, transmission)` for two-sided leaf lighting. Add `foliage_sheen(normal, toEye, visibility)` for a sky reflection and a broad sunlight highlight on waxy leaves.

For nonuniform scaling use `surface_normal(model_of(v), v.normal)` from `mesh_input.wgsl` in the vertex stage. Normalize its XYZ after interpolation. Multiply tangent handedness by its W to keep normal maps aligned on mirrored meshes.

### Broadleaf trees

Build a pair of tree meshes once, then reuse the same geometry for all instances of that variant.

```go
near, err := render.BroadleafTree(seed, 8, .33, true)
if err != nil {
    return err
}
far, err := render.BroadleafTree(seed, 8, .33, false)
if err != nil {
    return err
}
```

The parameters select the seed, number of main branches (4–16), approximate crown radius relative to tree height (0.16–0.55), and detail level. Both levels share local branch tips and a ground pivot. Place `Wood` and `Leaves` with the same transform and the same wind `Bend`. Add `Flutter` to the leaves only. Use a double-sided cutout showing a leafy twig with its base at UV (0.5, 0) and its tip at (0.5, 1).

`BranchTips` contains attachment positions in local space. Transform them with the tree matrix to position decorations. `LeafLight` contains one visibility weight per leaf vertex, estimated from the size and distance of clusters above it. A custom material can use these weights for canopy shading. They describe the tree itself and exclude neighbouring trees and terrain.

After creating materials, call `r.PrewarmMaterials()` alongside `r.PrewarmBuiltins()` if all rigid trees need to be visible on the first frame. This waits for the material pipelines at load time, including alpha masks, fading depth passes and the current sample count. Mirrored and skinned variants still compile on demand.

### Leaf lighting and hanging vines

For a packed branch mask, store two tangent slopes remapped from [−1, 1] to [0, 1] in red and green, pigment in blue and coverage in alpha. Use a linear RGBA8 texture. Supply the interpolated world tangent pointing along increasing U. The helper assumes positive handedness. Flip the decoded V slope for negative handedness. Keep the original smooth normal for shadow bias.

```wgsl
let n = normalize(in.normal);
let strength = 1.0 - smoothstep(16.0, 48.0, distance_to_eye);
let blade = foliage_detail_normal(n, in.tangent, texel.rg, strength);
let visibility = canopy_visibility(in.world, n, in.clip.xy);
let sheen = foliage_sheen(blade, to_eye, visibility);
```

`render.HangingVine(seed, 4, 12)` builds four hanging stems with up to twelve leaves per stem. A stem's root is at the mesh origin and the longest stem falls one unit down the Y axis. Place the mesh on a branch tip, scale it by the desired length and use a double-sided material. UV.x is 0.5 along the midrib. UV.y increases with drop so the free end can flutter. The generator accepts 1–16 stems and 2–64 leaves.

### Palm crowns

Build both meshes once and instance them at the trunk tip. Use the same seed and frond count to preserve each arch and tip position across levels of detail.

```go
near, err := render.PalmCrown(seed, 18, 19) // 19 leaflet pairs per frond
if err != nil {
    return err
}
far, err := render.PalmCrownCards(seed, 18, 6) // 6 segments per frond
if err != nil {
    return err
}
```

One unit is roughly the reach of a frond. Use an opaque material for the folded leaflets and a masked frond texture on the curved strips. UV.y supplies the wind flutter weight. Set `gfx.MaterialDesc.DoubleSided` on both materials to render both sides with the authored normals and a single set of indices. This disables meshlet normal cone rejection for those surfaces.

## Feather lighting

To opt in, include `#include "plumage.wgsl"` after `frame.wgsl` and `lit_pass.wgsl` in a material shader. Call `plumage_light(base, n, eye, fibre, visibility, sheen, transmission)` with linear RGB and unit world-space vectors for the surface normal, direction to the eye and tangent along the feather shaft.

Pass ambient and sun visibility in `visibility.xy`, respectively. A shader using `foliage.wgsl` can get both from `canopy_visibility`. The highlights follow the shaft. Vary `sheen` across the surface and use positive `transmission` for thin backlit edges. Both controls can vary within one mesh. The material’s shadow casting flag controls whether it contributes to the shadow map.

For close-ups, use `plumage_filtered` with the same arguments and one additional value, `dot(span, span)` where `span = fwidth(normalize(interpolatedNormal))`. This broadens narrow highlights as normals vary across a pixel. `plumage_eye(base, n, eye, visibility)` adds environment and direct reflections.

For repeating markings, compute a phase in radians and its screen footprint with `fwidth(phase)` before any fragment branches or discards. `plumage_bars(phase, footprint, duty)` integrates the covered portion of a stripe. A duty of 0.3 covers 30% of each cycle. As the pattern becomes too small to resolve it converges to this mean.

## Mountain clouds and relief

```go
p.Environment.Clouds = gfx.CloudLayer{
    BaseHeight: 1033, Thickness: 113, Density: .0085, Coverage: .313,
    Scale: 192, Distance: 1850, Steps: 16,
    Offset: mgl32.Vec2{originX-velocityX*elapsed, originZ-velocityZ*elapsed},
}
ridge := render.RidgeField{Seed: 731, Scale: 285, Amplitude: 190}
height := measuredHeight + mask*ridge.Height(absoluteX, absoluteZ)
```

Clouds are independent of fog. The renderer intersects each camera ray with the layer and stops at opaque depth. Use positive Thickness and Density, with Coverage in 0–1. Scale controls the width of cloud formations. The default scale is 180 metres, maximum distance 1,800 metres and count 12 steps, clamped to 1–48. Pass absolute offset minus wind travel to move the clouds. The noise repeats on both horizontal axes after 1,024 times Scale. The march skips empty regions and filters out noise frequencies too fine for the ray step. A compact single-scattering approximation colours the bank.

RidgeField is a deterministic elevation offset for terrain workers. Scale sets the broad ridge spacing. Amplitude controls the vertical contribution. Use absolute double-precision coordinates at tile boundaries and match the offset when placing vegetation. Apply a mask of zero where the original elevations must be preserved.

### Moving cloud shadows

Set `ShadowStrength` on the cloud layer before applying a profile.

```go
weather := render.HumidAtmosphere(1033)
weather.Clouds.ShadowStrength = .85
weather.Apply(&p.Environment, render.AtmosphereFrame{
    Origin: [2]float64{originX, originZ}, Seconds: seconds, GroundHeight: ground,
})
```

Zero disables cloud shadows. At one, direct sunlight follows the estimated transmission through the bank. The renderer clamps the setting to 0–1. Coverage, thickness and density still determine how much light reaches each point. Set the wind before calling `Apply`. Clearing the layer also clears its shadows.

Built-in PBR surfaces, foliage, ocean lighting, reflected sunlight in the ray tracer and directional fog scattering receive the shadows. Ambient light stays intact. Custom materials can include `cloud_shadow.wgsl` after `frame.wgsl` and multiply direct sunlight by `cloud_visibility(world)` in packet coordinates. The helpers `sun_shadow`, `canopy_sun` and `canopy_visibility` already include this factor.

Three samples along the sun ray estimate extinction using the broad cloud shapes. Fine billows and the thin sky layer are omitted. Shadows fade as the sun approaches the horizon. They extend beyond the geometry shadow cascades and work independently of `Sun.Shadows`, cloud viewing distance and view step count. Smooth analytic fog samples the shadow at the segment centre. Marched fog interpolates between samples spaced according to the projected cloud scale. No extra texture or render pass is required.

Run `go test . -run '^TestCloudShadow' -bench '^BenchmarkCloudShadows$'` to check the projection and compare 800 × 400 frames with synchronous readback. Set `GOD3_GFX_BACKEND=vulkan` to run on Vulkan.

## Ocean

Create the ocean once on the render thread. The renderer must outlive it.

```go
sea, err := r.NewOcean(render.OceanConfig{
    Grid: 224, Radius: 2500, WindAngle: 3.46, Amplitude: 1.48,
})
if err != nil {
    return err
}
defer sea.Close()
```

Append it once per frame after resetting the packet and before rendering.

```go
err := sea.Append(p, render.OceanFrame{
    Center: mgl32.Vec3{cameraX, seaLevel, cameraZ},
    Origin: [2]float64{originX, originZ}, Seconds: elapsed,
    Bed: terrainHeight,
})
if err != nil {
    return err
}
```

Center is in packet coordinates. Supply the absolute XZ position of the packet origin to preserve wave phase during rebasing. WindAngle is in radians from +X towards +Z. Bed is an optional `func(x, z float32) float32` returning terrain height in packet coordinates. Keep it cheap and local, since each vertex queries it. With nil Bed the shader uses deep water.

One indexed grid concentrates detail near the camera. The default 128 intervals per axis give 16,641 vertices. Choose 16–512 intervals, rounded up to even. Eight directional swells share precomputed row and column phases. Each update writes the existing vertex buffer once and adds one packet instance. Distance reduces geometric detail while the shader adds ripples, sun glints, sky reflections, whitecaps and shoreline foam.

The ocean receives cascaded sun shadows at displaced world positions. Shadows attenuate sunlight, foam and glints while preserving the sky reflection.

The displaced tangents provide normals and the area compression that drives whitecaps. Delayed compression leaves a foam trail. The material samples a shared, filtered 512 × 512 tile for four wind ripple scales and two foam scales. Shallow troughs flatten as they approach the bottom.

This is an opaque raster surface with an analytic sky reflection. It has no scene reflections, ray-tracing geometry, buoyancy or fluid solver. Omit the ocean entirely for inland scenes.
