# Rendering scenes in Go

Draw 3D worlds and 2D sprites in a window or render them to an image. Both the GPU and software backends work without a C compiler. Windows come from [platform](https://trogonengine.github.io/docs/platform/) and GPU access from [gpu](https://trogonengine.github.io/docs/gpu/).

## Install

```sh
go get github.com/trogonengine/render@latest
```

Needs Go 1.27 or later.

## Try it

From the repository root, run the sprite demo.

```sh
go run ./cmd/scene2d -integer -3d
```

It opens a window with sprites over a 3D scene. Drag a tile with the left button.

## Packages

| Package | What it does |
| --- | --- |
| [`render`](.) | The renderer: passes, shadows, materials, lighting and anti-aliasing |
| [`scenerender`](scenerender) | Draws a world from the world store and the asset registry |
| [`window`](window) | The engine's window, which drives the app's frames |
| [`wgpu`](wgpu) | The GPU backend, without cgo |
| [`null`](null) | The backend that draws nothing, for servers and tests |
| [`scene2d`](scene2d) | Sprites and tile maps, alone or over a 3D view |
| [`worldui`](worldui) | Screens on panels in the 3D scene |
| [`debugdraw`](debugdraw) | Lines and wire shapes in the 3D scene |
| [`testscene`](testscene) | Shared reference geometry |
| [`dynamicgi`](dynamicgi) | Moving lights, diffuse probes and a lighting report |
| [`geometrypages`](geometrypages) | Hierarchical mesh streaming |
| [`virtualtexture`](virtualtexture) | Tiled textures with an atlas and mip fallback |

## Materials and lighting

Open the [material graph](docs/materialgraph/index.html) in a desktop
browser. It exports constant PBR graphs as material source files and
procedural unlit graphs as WGSL. See the [graph guide](docs/materialgraph)
for registration and preview limits.

After changing to this material layout, **rebake existing material assets
and packs**, including imported glTF materials. Clear old bake caches first.
The source file schema stays at 1. For example, save this as `window.material`.

```json
{
  "schema_version": 1,
  "base_color": [0.72, 0.87, 0.94, 0.42],
  "roughness": 0.1,
  "metallic": 0,
  "alpha_mode": "blend",
  "glass_ior": 1.5,
  "clearcoat": 0.15
}
```

Use `gfx.AlphaBlend` for straight alpha in custom packets. A blended mesh
tests opaque depth and leaves it unchanged. Set `Config.TransparentShadows`
to cast raster shadows with coverage proportional to opacity. The
`NoCastShadows` material flag still takes precedence. [Ray tracing](docs/animated-rays.md)
uses opacity for shadows, occlusion and reflected layers. The renderer
sorts visible meshes and billboards back to front per camera. Explicit
billboard layers take priority. Sorting uses bounding sphere centres, so
intersecting surfaces may need separate parts. Assign a unique `MotionID`
to track blended PBR parts and billboards.

Use `GlassIOR` from 1 to 3 and positive `Thickness` for screen-space
refraction. Successive panes sample the scene through earlier panes,
with up to eight HDR snapshots per view. Zero thickness, foreground
obstructions and offscreen rays use the environment. Zero IOR disables
refraction.
`Clearcoat` controls smooth environment reflection. For skin, try
`"scatter": [0.7, 0.25, 0.12]` to soften the light boundary more in red.
Each strength runs from zero to one. This approximates diffuse scattering.

To follow moving objects in a mirror, set
`gfx.ProbePlacement.RefreshFrames` to the minimum refresh interval.
Zero keeps explicit captures. Requested captures take priority, then the
most overdue room refreshes. Each frame can capture one room plus the sky.

See [animated motion](docs/animated-motion.md) and
[animated ray tracing](docs/animated-rays.md) for tracking and budgets.
To profile command preparation install
`r.SetPassProfiler(func(s render.PassSample) { samples = append(samples, s) })`
between frames. Reset the sample slice before each render. Pass nil to
disable the callback. The numbers measure CPU encoding and recorded
draw and dispatch counts. GPU execution and queue submission are excluded.

For a single capture, call `samples, err := r.ProfileFrame(packet)` in
place of `r.Render(packet)`. This waits for GPU timestamps on supported
devices. Each sample's `GPU` duration sums the `GPUIntervals` render and
compute passes recorded inside that sample. Zero intervals means timing
was unavailable. A measured interval can round to zero on short passes.
Devices without timestamps and frames with over 1,024 native passes
return CPU samples only. A readback error can accompany valid CPU samples
after submission. Do not resubmit that frame.

The sum of these samples excludes work outside the listed passes,
including acceleration structure builds, submission and readback.
Use captures for diagnosis and keep the synchronous wait out of the
normal render loop.

## Scene lighting and streaming

The [room demo](dynamicgi/README.md) traces diffuse paths from a probe grid
through indexed meshes. Call `UpdateSceneGI` just before `Render` to spend
a fixed number of probes per frame on the GPU. The CPU path uses the same
geometry and lights. It is also useful for offline captures.

In Studio, choose the graphics features in project settings. The game video
menu exposes the same options. A host can call `SetGraphicsFeatures` between
frames. Hardware traversal requires a Vulkan build with
`-tags trogon_rayquery`. The Default preset enables rays when requested.
High enables rays even when native queries are off. Low skips them.

The scene plugin partitions meshes with at least 2,048 triangles by
submesh. Patches preserve material selection, skinning and morph targets.
Each extraction shares a 1 MiB detail budget across streams, up to
256 KiB per submesh. Coarse surfaces remain visible until their children
are ready. See [world streaming](docs/world-stream.md) for animation inputs.

Virtual textures apply to square, power-of-two sRGB base colors of at
least 1,024 texels on opaque standard materials. Linear normal and
metallic-roughness maps can share the same size and UV set. The plugin
streams up to four 128-pixel tiles per material per draw. On Vulkan,
DirectX 12 and Metal, asynchronous depth feedback rejects hidden UV
blocks. CPU clipping covers other backends and initial frames. Visible
regions across cameras share a tile budget. The plugin estimates motion
from each pose and its morph weights. A positive `MotionRadius` sets a
fixed bound in local metres for all clips. See
[virtual textures](virtualtexture/README.md) for atlas costs and fallback
behavior.

## Shadow filtering

With no preset, the renderer uses a Vogel disk for soft shadows and 12 samples per pixel for ambient occlusion. Use this path for reproducible packet captures and asset previews. Probe captures also use the reference shadow disk.

Call `r.SetPreset("Default")` between frames to smooth shadow edges during play. Game presets use concentric rings for soft shadows and combine all 16 rotation phases of the screen-space filter with eight occlusion samples per pixel. Adjacent sun maps overlap and blend over the last tenth of each inner cascade. Low disables ambient occlusion. High can replace the screen-space pass with ray tracing. An explicit `render.AAOff` keeps geometry single-sampled when comparing shadow filters.

## Sun shadow range

`gfx.Sun.ShadowDistance` sets the maximum view depth covered by the sun's shadow maps. Zero uses 40 metres. Lit surfaces fade the final cascade over its last 13%, matching foliage. Cloud shadows remain active past the end of the maps. [TestSunRange](sun_range_test.go) checks a shaded floor on both sides of the boundary.

## Camera looks and dynamic resolution

Run `CGO_ENABLED=0 go run ./cmd/looks`. Move with **Left/Right** between [post-process volumes](docs/post-processing.md) and press **Space** to compare the original. The sample applies exposure, colour grading, sharpening and chromatic aberration to the scene before the HUD.

For games with a frame budget, [dynamic resolution](docs/dynamic-resolution.md) uses measured frame costs to adjust the scene to 100%, 75% or 50% of each output dimension. The application supplies the measurements.

## Anti-aliasing

Use `render.Config{AntiAliasing: render.AAAuto}` for a viewport. Call
`SetAntiAliasing` between frames to change the mode. `AntiAliasing()` reports
the active filter. Explicit choices persist when the preset changes.

| Choice | Scene filtering |
| --- | --- |
| `AAAuto` | FXAA for Low, software and views without a preset. MSAA 4× for Default and High on supported devices. |
| `AAFXAA` | Directional edge filtering in the tone mapper, before HUD composition. One scene sample per pixel. |
| `AAMSAA4x` | Four geometry samples per pixel and a resolve into HDR. The software backend rejects this choice. |
| `AASpatial` | One geometry sample per pixel. Reconstruct edges at output resolution after lens effects, fog and grading. |
| `AAQuality` | Combine 4× MSAA with the spatial pass. On the software backend this resolves to `AASpatial`. |
| `AATemporal` | Jitter one geometry sample per pixel and accumulate the full scene at output resolution. |
| `AATemporal4x` | Combine temporal AA with 4× MSAA. The software backend falls back to `AATemporal`. |
| `AAOff` | One sample per pixel with no edge filter. |

The zero value preserves reference rendering. It uses MSAA 4× for Default
and High on supported hardware and leaves all other views unfiltered.
Use `AAAuto` to opt into filtering for single-sampled views as well.
FXAA uses viewport-clamped samples, including at reduced resolution. It can
soften high-contrast texture details. Spatial and temporal modes share one
extra RGBA16F surface per view at the output bucket size (8 bytes per pixel).
Both composite the HUD after filtering.

### Full-scene temporal AA

Use `render.Config{AntiAliasing: render.AATemporal}` for a moving camera.
Each view starts with a centred spatially filtered frame. The renderer then
cycles through eight subpixel positions. It accumulates display-linear
colour after atmosphere, bloom, lens effects and grading. Two additional
RGBA16F surfaces per view store colour and depth, adding 16 bytes per
allocated output pixel over spatial AA. The optional object motion pass adds one RGBA16F target at scene resolution.

Keep each camera in a stable view slot. Set `View.Lens.Cut` on the first
frame of each new shot. For a floating world, supply the absolute
`View.Lens.Origin` every frame, even with motion blur disabled. A change of
projection, target or dimensions, a large camera jump, a skipped view or
an incomplete submission resets accumulation. Custom geometry shaders
should use the supplied jittered `frame.view_proj` for rasterization.
Picking and shadow fitting use the stable camera.

The resolve projects scene depth into the previous camera, rejects depths
that disagree and limits old colour to the local 3×3 neighbourhood. It
reconstructs uncovered pixels from the current frame. Set a stable, nonzero `gfx.Instance.MotionID` on each moving opaque or masked
part. Each ID must be unique for the frame. The depth-tested motion pass
tracks those parts even if the instances are reordered. This includes skinning, morphs and their combination. For a teleport, change the ID. Wind, particles
and translucent surfaces can still leave short trails. Use
`SetAntiAliasing(render.AAQuality)` to compare with spatial AA at 4× MSAA.

### Foliage and capture settings

For foliage and fading geometry, set `Config{AntiAliasing: AATemporal4x, SampleCoverage: true}`.
On 4× MSAA targets, built-in lit materials estimate leaf coverage at each
sample and divide the samples between detail levels. This can reduce visible
grain during transitions. It adds fragment work and may shade more edges.
Single-sample targets keep the ordinary alpha test and pixel fades.
See [custom shader integration](OBJECTS.md#sample-coverage).

For mist behind leaves, enable `Config.SampleAtmosphere` as well. With
native 4× MSAA the tone mapper separates [fog at silhouettes](ATMOSPHERE.md#fog-at-silhouettes)
using the scene colour and depth samples. This also works with half-resolution fog.
Enable [temporal atmosphere filtering](ATMOSPHERE.md#filtering-moving-mist)
to reduce grain in the half-resolution fog and cloud pass. It keeps separate
history per view and works with any scene AA mode.

For stills and offline sequences, `Config{ResolutionScale: 2, AntiAliasing: AAOff}`
shades four independent samples in a 2×2 grid per output pixel. Each gets
its own depth, atmosphere, lens and tone mapping before averaging in
display-linear space. Readback and the HUD retain the requested dimensions.
Allow four times the scene pixels and ensure the doubled allocation bucket
fits the device texture limit. Adding MSAA on top costs 16 geometry samples
per output pixel. For scaled interactive views use 0.75 or 0.5 instead.

Run `go test -count=1 -v . -run '^Test(AntiAliasing|Supersampling|Temporal)'` for the software check.
On a Vulkan machine, set `GOD3_GFX_BACKEND=vulkan` to include MSAA. Set
`TROGON_AA_OUT` to an existing directory to save the native-resolution PNGs.


### Scaling and intermediate frames

Set `Config.Upscaler` to `render.UpscaleFSR1` to reconstruct a scene rendered at
75% of the output dimensions, or set `ResolutionScale: .5` to halve them.
This WGSL port of [AMD FidelityFX FSR 1](https://github.com/GPUOpen-Effects/FidelityFX-FSR)
uses edge-adaptive spatial upsampling (EASU) on the graded image and contrast-adaptive
sharpening (RCAS) before the HUD. With temporal AA, accumulation happens between
these steps. The zero value keeps the original bilinear filter.

For native temporal reconstruction, choose `render.AATemporal` and see the
[DLSS, XeSS and MetalFX setup guide](docs/high-end-rendering.md#dlss-xess-and-metalfx).
XeSS requires a startup call before the Vulkan device is created.

After `Render`, call `texture, ok, err := r.InterpolateView(viewIndex)` for a
GPU-generated midpoint between the previous and current temporal frames.
Check `ok` before using the texture. The first frame, a cut, or an incomplete
submission has no valid pair. The texture contains sRGB bytes in RGBA8Unorm,
with no HUD, and stays valid until the next render or settings change.
The caller controls presentation timing. This is Trogon's motion-based
interpolator. Newly exposed areas and large movements can produce artifacts.
It does not invoke NVIDIA DLSS, Reflex or AMD FSR Frame Generation.

For temporal upscaling and optional frame generation on Linux amd64, see
[AMD FSR 3 on Vulkan](docs/animated-motion.md#amd-fsr-3-on-vulkan).

## World-space UI

[worldui](worldui) shows screens on panels in the 3D scene, such as a
terminal on a wall. Pass `Panel.Show` a picture, such as that of
`offscreen.Window` in [ui](https://github.com/TrogonEngine/ui), and a function
that names the control at a point of it. The pass draws
panels texel for texel after tone mapping and hides pixels behind scene
depth. `Pass.Pick` casts the pointer's pixel onto the panels and hit-tests
the texel drawn there. `SetProbe` and `ProbeDepth` read the scene depth under
the pointer from the frame drawn, so hidden controls are not hit. `Clicker`
activates a control once per press and release over it.

Run `go test -count=1 -v ./worldui` for the software check. It compares every
pixel with the hit test at several panel sizes, distances and angles, clicks
controls through the depth probe and hides one behind a cube. Set
`TROGON_WORLDUI_OUT` to an existing directory to save the PNGs.

## Outlines and debug lines

`Renderer.SetOutlines` draws a line around selected entities, and
[debugdraw](debugdraw) draws depth-tested lines, boxes, capsules and other wire
shapes. See [outlines and debug lines](docs/outlines-and-debug-lines.md).

To draw distant objects as pictures, see [impostors](docs/impostors.md).

## Screens with glass

[screenui](screenui) draws the screens of a game over its frame, with panes of
glass that blur and bend what is behind them. It takes pictures, uniforms and
a shader, so it depends on no UI library. The package comment has the code for
`github.com/trogonengine/ui`.

Run `go test -count=1 -v ./screenui` for the software check, or set
`GOD3_GFX_BACKEND=vulkan` for the GPU.

## 2D scene

[scene2d](scene2d) draws sprites after tone mapping, alone or over a 3D view.
Sprites sort by layer, then by order in the scene. Hit testing uses the same
snapped pixel rectangles as drawing. The sample takes `core.InputEvent`
values headlessly and on screen.

`Pass.Show` lights the scene in 3D. Sprites take light with `Light`, stand out
and cast shadows with `Height`, and catch light on their edges with `Bevel` and
`Shine`. `Lighting` holds the ambient light, a sun and point lights in
front of the scene. `Effects` places the particles and lights of an
[effect](https://github.com/TrogonEngine/effects) between the sprites' layers.
A sprite with no `Light` keeps its exact colour.

`Scene.TileMaps` draws tile maps (core's `map2d.Tilemap`, as Studio paints
them) from their tileset texture, the nearest texel, with no mip blur or
bleeding between tiles. Each shown layer is one draw of the tiles in view,
culled in 16 by 16 cell chunks. The pass keeps each map's tiles and builds
them again only when the map's `Rev` changes. A map's `Layer` puts it under
the sprites of that layer and over lower ones; `Layers` moves single map
layers, a foreground over the player for one.

Run `go test -count=1 -v ./scene2d` for the software check. It covers integer
and fractional scaling, hit testing, draw order, a drag and the overlay on the
3D test scene. Set `TROGON_SCENE2D_OUT` to an existing directory to save the
PNGs. Run the same sample in a window with
`go run ./cmd/scene2d -integer -3d`, then drag a tile with the left button.

## Particles

A billboard names a `gfx.ParticleLook` in the frame packet: its shader, the
shader's parameters, how much it takes the scene's light, and how it blends
with what is behind: by alpha, added, or premultiplied. Lit particles take the
sun and the clustered lights with their shadows, the environment or room probe,
and the irradiance volume.

A look's `Texture` is drawn over each particle, tinted by its colour; the
shader sees it too. `Atlas` cuts it into columns by rows of frames, and
`Flipbook` picks each particle's frame over its life or at a rate in frames
per second, looped or held on the last, cross-faded into the next with
`Blend`, from a start of its own with `Random`. `Soft` fades particles out
over that many metres in front of the scene behind them. A view with soft
particles copies its depth once before the transparent pass; a frame without
textured, animated or soft looks draws as before. The 2D scene draws textures,
atlases and flipbooks the same way; it has no depth, so `Soft` does not apply
there. Textures are sampled at a mip level worked out per particle from its
size on screen, so the particle shaders take no slopes.

`AddParticleShader` adds a shader from one WGSL function. It compiles at once
and returns the author's mistakes. Adding a name again replaces it, and the old
text stays in use if the new one fails. [particle.wgsl](shaders/particle.wgsl)
describes the function. `scene2d.Pass` takes the same shaders.

Billboards do not cast shadows.

## Characters

A mesh with `Skin` is posed by the palette that its instance names.
`FramePacket.AddPalette` adds one with the joints that the character has. All
palettes of a frame share `gfx.MaxFrameJoints`, about 1,000 characters of 60
joints. `Stats().JointOverflows` counts those left out.

Skinned meshes take LODs as rigid ones do, finer where the joints stretch them.
They draw whole, without meshlet culling, and ray tracing leaves them out.

## Morph targets

`gfx.morph_weights` on a `gfx.mesh_instance` blends the mesh towards its morph
targets. In a frame packet, `AddMorphs` adds the weights and `Instance.Morphs`
names them. The vertex shader morphs before it skins, in every pass: depth,
shadows, colour, picking and probes.

- An instance takes its `gfx.MaxActiveMorphs` strongest weights, whatever their
  sign. `Stats().Morphs` counts the rest.
- Bounds grow by what the weights can move, and a morphed instance picks finer
  LODs when its targets stretch it. It draws whole, without meshlet culling.
- A scene without morph targets builds no extra program and draws the same.
- Ray tracing leaves morphed instances out. A custom vertex shader registered
  with `RegisterShader` still draws the base shape.

### Custom shading on a moving face

Use `RegisterMorphMaterial` to give the mesh your own fragment shader while
keeping the lit vertex stage. For example, tint the surface by its normal.

```go
const fragment = `@fragment fn fs_main(in: LitOut) -> @location(0) vec4<f32> {
    let rgb = normalize(in.normal) * 0.5 + vec3<f32>(0.5);
    return vec4<f32>(rgb, 1.0);
}`
if err := r.RegisterMorphMaterial("face.normals", fragment); err != nil {
    return err
}
mat, err := r.CreateMaterial(&gfx.MaterialDesc{Shader: "face.normals"})
```

Use `mat` as the instance material after checking `err`. The
[shared vertex stage](shaders/lit_vertex.wgsl) supplies `LitOut`, frame
and material bindings, and mesh functions. Reload with the fragment source
alone. The renderer selects the skin and morph layouts automatically and
reserves `SKINNED` and `MORPHED`, leaving up to 30 authored feature names.
For masked or fading materials, apply the same fragment coverage as
[the lit shader](shaders/lit.wgsl).

Set `TROGON_MORPH_OUT` to an existing directory and run `TestMorphPicture` to
save a strip of one shape at several weights.

## Area lights

`gfx.LightRect` and `gfx.LightDisc` are lights with a size: a rectangle of
`Width` by `Height` metres, or a disc `Width` across, facing `Direction`, its
height along `Up`. They light only their front unless `TwoSided`. The
specular and diffuse light are integrated over the shape with linearly
transformed cosines; the tables are fitted in Go to the GGX lobe
(`go test -run TestLTCTable -ltc.write .` rebuilds `ltc_table.go`).
`Intensity` is the same as a point light's, spread over the shape. The
clusters bin them by their extent and `Range`. With `Shadows`, one casts its
shadow from its centre, as a spot light would, over 150 degrees around its
front (and its back too when `TwoSided`): one shadow slot, two when
two-sided. The penumbra widens with the light's size, up to the filter's
limit, as a spot light's with `Radius`; an area light's `Radius` is not
used. Dynamic GI sees an area light as a point at its centre whose light
leaves by the cosine of its face and starts to fall off at its size. On an
entity, `gfx.light` with type `rect` or `disc` faces its -Z with its height
along its +Y.

## Fog, decals and the camera's lens

| Component | What it does |
| --- | --- |
| `gfx.fog` | Fog that thins out with height, from the entity's height up. It covers the scene and the sky, glows towards the sun with `Sun`, and particles take it at their own distance. The first one in the world counts. |
| `gfx.decal` | Projects a material onto what lies in the entity's box, along its -Z. It takes the scene's light and shadows and fades on surfaces turned away from it. |
| `gfx.lens` | On the camera's entity: auto exposure, vignette, film grain, and depth of field by f-stop and focus distance. |
| `gfx.air`, `gfx.clouds`, `gfx.fog_volume`, `gfx.sky_optics`, `gfx.aurora` | The atmosphere of a planet, painted clouds, patches of fog, rainbows and halos, and northern lights. See [docs/sky.md](docs/sky.md#in-a-scene). |
| `gfx.post_volume` | A camera look in a place: exposure, grading, a colour table, lens flare, halation, local exposure and stylised looks. See [docs/camera-looks.md](docs/camera-looks.md). |
| `gfx.heat_haze` | Hot air that bends the light behind it, over a fire, asphalt or an engine. See [docs/camera-looks.md](docs/camera-looks.md#hot-air). |
| `gfx.clip_play` | Plays the baked motion of a mesh, for crowds and imported caches. See [docs/ground.md](docs/ground.md#baked-motion-for-crowds). |
| `gfx.cloth`, `gfx.cloth_collider` | Make a sheet of cloth from the mesh of the entity, and mark the bodies that push it. See [docs/ground.md](docs/ground.md#cloth). |
| `gfx.tracks`, `gfx.track_source` | Keep footprints and wheel tracks around the camera, and mark what presses them. See [docs/ground.md](docs/ground.md#tracks-in-snow-sand-and-mud). |
| `gfx.grass`, `gfx.grass_pusher` | Let plants bend away around the camera, and mark what pushes them. See [docs/ground.md](docs/ground.md#grass-that-bends-away). |
| `gfx.hair_volume` | Let the hair around a head shade itself. See [docs/ground.md](docs/ground.md#hair-that-shades-itself). |

They are also plain fields of the frame packet: `Fog`, `Decals` and `View.Lens`.
A scene without them renders the same pixels with the same passes as before.

- By default a decal covers every opaque surface in its box, including a character walking through.
  Keep boxes thin. One frame draws at most `gfx.MaxDecals` per view and counts
  the rest in `Stats().Decals`.
- Particles have no depth of their own, so depth of field blurs them like what
  is behind them. The Low preset leaves depth of field out.
- Captures of a world get its fog and decals but no lens.

To keep marks on the floor while characters cross them, set a filter between
frames. For example, if the floor has its own material, use

```go
err := r.SetDecalFilter(render.DecalFilter{
    Receiver: func(_ int, i gfx.Instance) bool { return i.Material == floorMaterial },
})
```

An optional `Projector func(gfx.Decal) bool` selects which decals share this
receiver set. Other decals still project everywhere. Filtering adds a depth
pass for each view with decals. Excluded meshes still occlude receivers,
though exactly coplanar surfaces sharing the same depth are indistinguishable.
Call `r.SetDecalFilter(render.DecalFilter{})` to disable it and release its targets.

Use `SetDecalChannels` to choose the material inputs per projector. For
example, two projectors can share one material while only one glows.

```go
err := r.SetDecalChannels(func(d gfx.Decal) render.DecalChannels {
    if d.Order == 1 {
        return render.DecalAll &^ render.DecalEmissive
    }
    return render.DecalAll
})
```

The six flags control base RGB, normal, metallic, roughness, occlusion and
emission. Conventional decals composite a shaded color onto the scene.
With an input disabled they use the projector tint, surface geometry
normal, zero metal, full roughness, no material occlusion or no emission
respectively. Alpha and angle fade still apply. Pass `nil` to
`SetDecalChannels` to restore every channel.

### Change only the receiving surface's roughness

For a wet patch, use a low-roughness material and select its projectors
with `SetSurfaceDecals`. The opaque pass blends the selected channels into
the receiver before lighting. The receiver keeps every other channel.
Here, water changes the reflection while the floor retains its color.

```go
if err := r.SetSurfaceDecals(func(d gfx.Decal) bool {
    return d.Material == water
}); err != nil {
    return err
}
if err := r.SetDecalChannels(func(d gfx.Decal) render.DecalChannels {
    if d.Material == water {
        return render.DecalRoughness
    }
    return render.DecalAll
}); err != nil {
    return err
}
```

Use the same packet decals as before. Up to eight selected boxes can
share a set of atlas textures. A packet exceeding that limit or using
different atlas sets returns a render error. The boxes blend in stable
`Order` sequence, before conventional decals. Each blend uses the
projector's base texture alpha, material alpha, tint alpha and angle
fade. A channel selection of zero leaves the surface alone. The receiver
filter also works for these boxes and splits mixed batches as needed.

Built-in PBR and surface graph receivers include rigid, skinned and
morphed draws. Unlit and third-party shaders, probe captures and the
ray-tracing scene keep their original inputs. The extra shader variant and uniform
are created on demand. Every participating fragment checks the selected
boxes, so keep the list short. Pass `nil` to `SetSurfaceDecals` to release
the projector data and return to conventional projection.

Run `go test -count=1 . -run 'Fog|Decal|Exposure|Vignette|DepthOfField'` for
the checks against computed pixels. Set `TROGON_ATMOSPHERE_OUT` to an existing
directory and run `TestAtmospherePictures` to save the PNGs.

## Vulkan device lifetime on Linux

Render owns headless instances and their adapters and devices. A window lends its platform device to `wgpu.Adopt`. Closing Render drains its submissions and releases the resources it created. The platform then closes the swapchain, surface, device and instance. Repeated Close calls are safe. A failed preflight leaves teardown with the original owner.

On Linux amd64 and arm64 the Vulkan backend checks for NVIDIA's already loaded thread-local storage helper while its first Vulkan adapter is live. It keeps one reference for the process lifetime to prevent static TLS exhaustion across window restarts. The lookup uses `RTLD_NOLOAD`. Failure to find the helper leaves the normal loader behavior intact. The integrated GPU module applies the same rule to direct adapter requests, headless rendering and window creation.

Run `TROGON_LIFETIME=1 GOD3_GFX_BACKEND=vulkan xvfb-run -a go test -count=1 -v ./cmd/internal/integration -run '^TestVulkanWindowReopen$'` from the SDK. Run `TestVulkanReopen` and `TestVulkanOpenRecovery` in separate processes to exercise headless startup and recovery after a rejected adapter.

For opaque custom materials, use `clip_position(in)` from `mesh.wgsl` with `@builtin(position) @invariant` on the vertex output. The depth prepass uses the same calculation and precision. A mismatch can leave holes where the color pass fails its depth test.

## Native GPU roadmap

Windowed and headless rendering request the same [optional features](internal/gpupolicy/features.go). Vulkan uses the adapter’s limits and checks the minimum for built-in passes. Multi-draw culling needs both `MultiDrawIndirect` and `IndirectFirstInstance`. If either is missing, [batches above 32 instances](lod.go) skip meshlet culling.

Built-in graphics passes [share shader modules](docs/native-shaders.md#sharing-built-in-graphics-modules) when their expanded WGSL matches. Vulkan compiles embedded graphics and compute shaders to [SPIR-V](docs/native-shaders.md). Project shaders and hot reloads keep WGSL interface validation. [Device limits](docs/limits.md) are checked at setup, pipeline creation and resize. Offscreen work on a window's Vulkan queue preserves the swapchain semaphores for the submission that draws to the window.

The window still owns device creation. Direct3D 12 and Metal default to WGSL. Set `TROGON_CROSS_SPIRV=1` before opening Studio or a game to try [SPIR-V translation for embedded modules](docs/native-shaders.md#direct3d-12-and-metal). [Compute ray tracing](raytrace.go) remains available without hardware ray queries.

From the Linux SDK checkout, compare windowed and headless capabilities with `GOD3_GFX_BACKEND=vulkan xvfb-run -a go test -count=1 -v ./cmd/internal/integration -run TestVulkanWindowMatchesHeadless`.

Run these checks from [Waterworks](https://github.com/TrogonEngine/waterworks) before and after each step. The benchmark needs a desktop.

```sh
export CGO_ENABLED=0 GOGPU_GRAPHICS_API=vulkan
GOD3_GOLDEN_BACKENDS=vulkan go test -count=1 -v ./cmd/headless -run '^TestGoldenStoreMeshletCulling$'
go run -tags dev ./cmd/game -bench=refgame.r5.find
```

The [culling test](https://github.com/TrogonEngine/waterworks/blob/main/cmd/headless/store_cull_test.go) must run without skipping, cull at least 70% of meshlets and preserve every pixel. Compare `draws_p99` and `period_p99_ns` on the same GPU, driver, preset and resolution.

## Change a shader

Run `go generate .` after editing the WGSL. It regenerates the Go structs that match the shaders.

## Test

```sh
GOWORK=off CGO_ENABLED=0 go test -short ./...
```

## Releases and license

[Module version](VERSION) · [Release policy](https://trogonengine.github.io/docs/trogon/versions/)

No license has been chosen for this module yet.
