# Trogon Render

Draws Trogon worlds in 3D and 2D, in a window or straight to a picture. It runs on the GPU or in software, with no C compiler. Windows come from [platform](https://github.com/TrogonEngine/platform) and GPU access from [gpu](https://github.com/TrogonEngine/gpu).

[Documentation](https://trogonengine.github.io/docs/render/) · [All modules](https://trogonengine.github.io/docs/#modules) · [Changelog](CHANGELOG.md)

## Install

```sh
go get github.com/trogonengine/render@latest
```

Needs Go 1.27 or later.

## Try it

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
| [`scene2d`](scene2d) | Sprites, alone or over a 3D view |
| [`worldui`](worldui) | Screens on panels in the 3D scene |
| [`testscene`](testscene) | Shared reference geometry |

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
allocated output pixel over spatial AA. The optional rigid motion pass adds one RGBA16F target at scene resolution.

Keep each camera in a stable view slot. Set `View.Lens.Cut` on the first
frame of each new shot. For a floating world, supply the absolute
`View.Lens.Origin` every frame, even with motion blur disabled. A change of
projection, target or dimensions, a large camera jump, a skipped view or
an incomplete submission resets accumulation. Custom geometry shaders
should use the supplied jittered `frame.view_proj` for rasterization.
Picking and shadow fitting use the stable camera.

The resolve projects scene depth into the previous camera, rejects depths
that disagree and limits old colour to the local 3×3 neighbourhood. It
reconstructs uncovered pixels from the current frame. Set a stable, nonzero `gfx.Instance.MotionID` on each moving rigid
part. Each ID must be unique for the frame. The depth-tested motion pass
tracks those parts even if the instances are reordered. It skips untagged
scenery, skins and morphs. For a teleport, change the ID. Wind, particles
and skeletal deformation can still leave short trails. Use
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

After `Render`, call `texture, ok, err := r.InterpolateView(viewIndex)` for a
GPU-generated midpoint between the previous and current temporal frames.
Check `ok` before using the texture. The first frame, a cut, or an incomplete
submission has no valid pair. The texture contains sRGB bytes in RGBA8Unorm,
with no HUD, and stays valid until the next render or settings change.
The caller controls presentation timing. This is Trogon's motion-based
interpolator. Newly exposed areas and large movements can produce artifacts.
It does not invoke NVIDIA DLSS, Reflex or AMD FSR Frame Generation.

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
`Shine`. `Lighting` holds the ambient light, a sun and up to 16 point lights in
front of the scene. `Effects` places the particles and lights of an
[effect](https://github.com/TrogonEngine/effects) between the sprites' layers.
A sprite with no `Light` keeps its exact colour.

Run `go test -count=1 -v ./scene2d` for the software check. It covers integer
and fractional scaling, hit testing, draw order, a drag and the overlay on the
3D test scene. Set `TROGON_SCENE2D_OUT` to an existing directory to save the
PNGs. Run the same sample in a window with
`go run ./cmd/scene2d -integer -3d`, then drag a tile with the left button.

## Particles

A billboard names a `gfx.ParticleLook` in the frame packet: its shader, the
shader's parameters, how much it takes the scene's light, and whether it adds
to what is behind. Lit particles take the sun and the clustered lights with
their shadows, the environment or room probe, and the irradiance volume.

`AddParticleShader` adds a shader from one WGSL function. It compiles at once
and returns the author's mistakes. Adding a name again replaces it, and the old
text stays in use if the new one fails. [particle.wgsl](shaders/particle.wgsl)
describes the function. `scene2d.Pass` takes the same shaders.

Billboards do not cast shadows and do not fade where they meet a surface.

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
- Materials with a shader of their own draw the base shape. Ray tracing leaves
  morphed instances out.

Set `TROGON_MORPH_OUT` to an existing directory and run `TestMorphPicture` to
save a strip of one shape at several weights.

## Fog, decals and the camera's lens

| Component | What it does |
| --- | --- |
| `gfx.fog` | Fog that thins out with height, from the entity's height up. It covers the scene and the sky, glows towards the sun with `Sun`, and particles take it at their own distance. The first one in the world counts. |
| `gfx.decal` | Projects a material onto what lies in the entity's box, along its -Z. It takes the scene's light and shadows and fades on surfaces turned away from it. |
| `gfx.lens` | On the camera's entity: auto exposure, vignette, film grain, and depth of field by f-stop and focus distance. |

They are also plain fields of the frame packet: `Fog`, `Decals` and `View.Lens`.
A scene without them renders the same pixels with the same passes as before.

- A decal covers everything in its box, also a character walking through.
  Keep boxes thin. One frame draws at most `gfx.MaxDecals` per view and counts
  the rest in `Stats().Decals`.
- Particles have no depth of their own, so depth of field blurs them like what
  is behind them. The Low preset leaves depth of field out.
- Captures of a world get its fog and decals but no lens.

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

Trogon is before 1.0, so a release can change an API or a file format in place. Each module has its own [version](VERSION) and tag. The [SDK](https://github.com/TrogonEngine/trogon) tests updates before it adopts them. See the [release policy](https://github.com/TrogonEngine/trogon/blob/main/docs/versions.md).

No license has been chosen for this module yet.
