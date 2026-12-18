# Trogon Render

Extract scenes with [scenerender](scenerender). Use [window](window) and [wgpu](wgpu) for desktop rendering or [null](null) for CPU-only builds. Run `go generate .` to refresh shader types.

Copy the [fork replacements](go.mod) into your app, including [platform](https://github.com/TrogonEngine/platform) for window feature negotiation and [gpu](https://github.com/TrogonEngine/gpu) for device access.

Go 1.27.1 · `GOWORK=off CGO_ENABLED=0 go test -short ./...`

See [Rendering large object populations](OBJECTS.md) for static scenery, moving props, instancing, visibility and CPU benchmarks.

See [Outdoor lighting, wind, clouds and oceans](ATMOSPHERE.md) for material settings, weather, terrain relief and animated water.

See [Camera effects](LENS.md) for motion blur, depth of field, vignette and colour controls.

## Native GPU roadmap

Windowed and headless rendering request the same [optional features](internal/gpupolicy/features.go). Vulkan uses the adapter’s limits and checks the minimum for built-in passes. Multi-draw culling needs both `MultiDrawIndirect` and `IndirectFirstInstance`. If either is missing, [batches above 32 instances](lod.go) skip meshlet culling.

Next, check each pass against device limits. Start with a Vulkan pipeline that accepts SPIR-V from [shader](https://github.com/TrogonEngine/shader). Keep [compute ray tracing](raytrace.go) for devices without hardware ray queries.

From the Linux SDK checkout, compare windowed and headless capabilities with `GOD3_GFX_BACKEND=vulkan xvfb-run -a go test -count=1 -v ./cmd/internal/integration -run TestVulkanWindowMatchesHeadless`.

Run these checks from [Waterworks](https://github.com/TrogonEngine/waterworks) before and after each step. The benchmark needs a desktop.

```sh
export CGO_ENABLED=0 GOGPU_GRAPHICS_API=vulkan
GOD3_GOLDEN_BACKENDS=vulkan go test -count=1 -v ./cmd/headless -run '^TestGoldenStoreMeshletCulling$'
go run -tags dev ./cmd/game -bench=refgame.r5.find
```

The [culling test](https://github.com/TrogonEngine/waterworks/blob/main/cmd/headless/store_cull_test.go) must run without skipping, cull at least 70% of meshlets and preserve every pixel. Compare `draws_p99` and `period_p99_ns` on the same GPU, driver, preset and resolution.

[Trogon SDK](https://github.com/TrogonEngine/trogon) · No project-wide license selected.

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
| `AAOff` | One sample per pixel with no edge filter. |

The zero value preserves reference rendering. It uses MSAA 4× for Default
and High on supported hardware and leaves all other views unfiltered.
Use `AAAuto` to opt into filtering for single-sampled views as well.
FXAA uses viewport-clamped samples, including at reduced resolution. It can
soften high-contrast texture details. All of these modes work on the current frame alone. Fine moving details
can still shimmer. The spatial pass uses one extra RGBA16F target per view
at the output bucket size (8 bytes per pixel). The HUD is composited
afterwards and retains its native sharpness.

For foliage and fading geometry, set `Config{AntiAliasing: AAQuality, SampleCoverage: true}`.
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

Run `go test -count=1 -v . -run '^Test(AntiAliasing|Supersampling)'` for the software check.
On a Vulkan machine, set `GOD3_GFX_BACKEND=vulkan` to include MSAA. Set
`TROGON_AA_OUT` to an existing directory to save the native-resolution PNGs.

## World-space UI

[worldui](worldui) shows [gameui](https://github.com/TrogonEngine/gameui)
screens on panels in the 3D scene, such as a terminal on a wall. Paint a
laid-out frame to an image and pass both to `Panel.Show`. The pass draws
panels texel for texel after tone mapping and hides pixels behind scene
depth. `Pass.Pick` casts the pointer's pixel onto the panels and hit-tests
the texel drawn there. `SetProbe` and `ProbeDepth` read the scene depth under
the pointer from the frame drawn, so hidden controls are not hit. `Clicker`
activates a control once per press and release over it.

Run `go test -count=1 -v ./worldui` for the software check. It compares every
pixel with the hit test at several panel sizes, distances and angles, clicks
controls through the depth probe and hides one behind a cube. Set
`TROGON_WORLDUI_OUT` to an existing directory to save the PNGs.

## 2D scene

[scene2d](scene2d) draws sprites after tone mapping, alone or over a 3D view.
Sprites sort by layer, then by order in the scene. Hit testing uses the same
snapped pixel rectangles as drawing. The sample takes `core.InputEvent`
values headlessly and on screen.

Run `go test -count=1 -v ./scene2d` for the software check. It covers integer
and fractional scaling, hit testing, draw order, a drag and the overlay on the
3D test scene. Set `TROGON_SCENE2D_OUT` to an existing directory to save the
PNGs. Run the same sample in a window with
`go run ./cmd/scene2d -integer -3d`, then drag a tile with the left button.

## Releases

This module has its own [version](VERSION). A release tag must match that file. The [SDK](https://github.com/TrogonEngine/trogon) tests compatible updates before adopting them.

[Changelog](CHANGELOG.md) · [Release policy](https://github.com/TrogonEngine/trogon/blob/main/docs/versions.md)
