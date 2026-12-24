# High-end rendering

Run these commands from the render module in the engine workspace. Use matching
revisions of the core, GPU and platform modules. All features here are opt-in.
Only the three native upscalers need a separate bridge build. The Go application
can still use `CGO_ENABLED=0`.

## DLSS, XeSS and MetalFX

Choose a physical GPU and set `render.Config{AntiAliasing: render.AATemporal,
ResolutionScale: .5}`. Use an infinite reverse-Z perspective view, supply stable
`MotionID` values for moving instances, and set `view.Lens.Cut` on discontinuities.
Disable spatial upscaling. Use one of the following methods before drawing.

| Method | Device | Bridge |
| --- | --- | --- |
| `r.SetDLSS(path)` | Vulkan on a supported NVIDIA GPU | `libtrogon_dlss.so` or `trogon_dlss.dll` |
| `r.SetXeSS(path)` | Vulkan with XeSS requirements enabled at startup | `trogon_xess.dll` |
| `r.SetMetalFX(path)` | Metal on a supported Mac | `libtrogon_metalfx.dylib` |

Pass the absolute path of a trusted bridge. The SDK checks device and resolution
support when the first frame creates its context. Check errors from both setup
and rendering. Call `r.SetTemporalAdapter(nil)` between frames to return to
built-in temporal AA. Each view has its own history. Resizing recreates its
context after outstanding submissions finish.

XeSS also needs to request Vulkan features and extensions before device creation.
Use the same path for both calls. For a windowed app, keep preparation active
through the plugin's device initialization.

```go
release, err := render.PrepareXeSS(path)
if err != nil {
    return err
}
dev, err := wgpu.Open(wgpu.Config{Backend: gfx.BackendVulkan, NoFallback: true})
release()
if err != nil {
    return err
}
defer dev.Close()
r, err := render.New(dev, render.Config{AntiAliasing: render.AATemporal, ResolutionScale: .5})
if err != nil {
    return err
}
defer r.Close()
if err := r.SetXeSS(path); err != nil {
    return err
}
```

The bridges process normalized display-linear RGBA16F after tone mapping and
before UI composition. They receive finite depth, unjittered motion vectors,
pixel jitter and a history reset bit. They implement super resolution only.

### Building a bridge

Use CMake 3.20 or later. Vulkan builds need a C++17 compiler and the Vulkan SDK.
The repository contains [bridge source](../tools/temporalsr/). Supply vendor
SDKs and runtimes separately and follow their distribution terms.

For [NVIDIA DLSS](https://github.com/NVIDIA/DLSS), use the complete x86-64 SDK,
including its large binary files. Set `PROJECT_ID` to your game's GUID and
place the release DLSS runtime from the SDK alongside the bridge.

```sh
cmake -S tools/temporalsr -B build/dlss -DCMAKE_BUILD_TYPE=Release \
  -DDLSS_SDK=/absolute/path/to/DLSS -DPROJECT_ID="$PROJECT_ID"
cmake --build build/dlss --config Release
```

For [Intel XeSS-SR](https://github.com/intel/xess/blob/main/doc/xess_sr_developer_guide_english.md),
build on Windows x64. Place the matching `bin/libxess.dll` next to the executable.

```powershell
cmake -S tools/temporalsr -B build/xess -A x64 -DXESS_SDK=C:/SDKs/xess
cmake --build build/xess --config Release
```

For [Apple MetalFX](https://developer.apple.com/documentation/metalfx/mtlfxtemporalscaler),
use the macOS SDK with MetalFX and an Objective-C++ compiler.

```sh
cmake -S tools/temporalsr -B build/metalfx -DCMAKE_BUILD_TYPE=Release \
  -DCMAKE_OSX_DEPLOYMENT_TARGET=13.0
cmake --build build/metalfx --config Release
```

To build and test MetalFX in one step on a Mac, run
`bash tools/temporalsr/check-metalfx.sh`. This uses the macOS SDK from
[Apple's command-line tools](https://developer.apple.com/documentation/xcode/installing-the-command-line-tools/).
The script also checks neural sampling, cutout and blended visibility,
multi-view splats, spectral dispersion, absorption and glass shadows.
It prints the path to a temporary directory containing the bridge and logs.
For an offline check, place the script, `metalfx.mm`, `frame.h` and a
matching `render.test` in one folder. Build the Apple silicon executable with
`CGO_ENABLED=0 GOOS=darwin GOARCH=arm64 go test -c -o render.test .`.
The offline folder needs no Go installation on the Mac.

To exercise motion, camera cuts, a resolution change, two Vulkan views and detachment, set
`GOD3_GFX_BACKEND` to `vulkan` or `metal`, and set `TROGON_DLSS`, `TROGON_XESS`
or `TROGON_METALFX` to the absolute bridge path. Run
`go test -count=1 -v -run TestNativeSuperResolution .`. Unconfigured cases skip.

## HDR10 output

Enable HDR for the target display, set `window.Config.HDR10`, and configure
`render.Config.Display` in nits. Leave `ScRGB` off. The window requires
`A2B10G10R10_UNORM_PACK32` paired with the Vulkan
[HDR10 ST 2084 color space](https://docs.vulkan.org/refpages/latest/refpages/source/VkColorSpaceKHR.html).
Initialization fails if the pair is unavailable. Where supported, Vulkan also
receives static mastering metadata for the selected peak.

```sh
go run ./cmd/looks -hdr10 -white 203 -peak 1000 -ui 160
go run ./cmd/looks -hdr10 -out captures
```

For offscreen output set `render.Config.ColorFormat` to
`gfx.FormatRGB10A2Unorm`. The final pass composites the UI in linear light,
converts Rec.709 to BT.2020, and applies PQ. `ReadLinearView` returns linear
Rec.709 with 80 nits per unit. `ReadView` gives an 8-bit SDR preview.
`r.WriteHDR10PNG(view, writer)` preserves the original 10-bit code values in
a 16-bit RGB PNG with [full-range BT.2100 PQ metadata](https://www.w3.org/TR/png-3/#cICP)
and ten significant bits per channel. The demo's `-hdr10 -out` writes both
forms, for example `neutral.png` and `neutral.hdr.png`. Use a viewer that
recognizes the PNG `cICP` chunk for the latter. An offscreen capture checks
the rendered signal. Physical HDR presentation still needs a compatible display.

## Aperture and spectral tracing

```go
camera := render.StandardCamera()
camera.Focal, camera.Aperture, camera.Focus = 85, 1.4, 2.5
camera.Iris = gfx.Iris{Blades: 7, Roundness: .25, Rotation: .3, Squeeze: 1.5, CatEye: .45}
if err := camera.Apply(&packet.Views[0], 24, nil); err != nil {
    return err
}
frame, err := r.TraceReference(ctx, packet, render.ReferenceSettings{
    Samples: 64, Bounces: 4, Seed: 42, Spectral: true, ThinLens: true,
})
```

Focal length is in millimetres, aperture in f-stops and focus in metres.
The zero iris gives a circular opening. Choose 3–16 blades and a rotation in
radians. Roundness and peripheral cat-eye strength range from 0 to 1. Horizontal
squeeze accepts 0.25–4 and defaults to 1. Real-time depth of field uses the
same aperture shape as the reference camera. Low quality disables depth of field.

Use one populated, offscreen perspective view on a desktop compute device.
`ThinLens` samples the pupil for each path and preserves centre-ray depth,
motion and object IDs. `Spectral` traces one wavelength per path over 16 bands
from 400 to 700 nm. Use a multiple of 16 samples up to 1024. Materials and
lights use spectra reconstructed from RGB. The integrator combines their
responses at each bounce and converts the result with a calibrated
[CIE 1931 observer](https://cie.co.at/datatable/cie-1931-colour-matching-functions-2-degree-observer).
Both switches also work independently on `film.Job` for EXR sequences.

### Glass and dispersion

Use `gfx.AlphaBlend` with a nonzero `GlassIOR`. For a closed prism, sphere
or bottle, set `SolidGlass` and give every face an outward normal. The
reference tracer follows the ray through the mesh and measures the distance
travelled inside it. A flat window uses `SolidGlass: false` and the authored
`Thickness` in metres. Its two parallel faces count as one scattering event.

```go
glass, err := r.CreateMaterial(&gfx.MaterialDesc{
    Alpha: gfx.AlphaBlend,
    Params: gfx.MaterialParams{
        BaseColor:  mgl32.Vec4{1, 1, 1, 1},
        GlassIOR:   1.55,
        Absorption: mgl32.Vec3{.055, .018, .009},
        Optics:     gfx.MaterialOptics{SolidGlass: true, AbbeNumber: 18},
    },
})
```

The RGB integrator uses a fixed index. Spectral captures use the two-term
Cauchy approximation from [KHR_materials_dispersion](https://github.com/KhronosGroup/glTF/blob/main/extensions/2.0/Khronos/KHR_materials_dispersion/README.md).
Each path samples its refractive index at a wavelength within its observer
band. This keeps narrow beams from splitting into 16 isolated streaks.
A smaller positive Abbe number produces a wider spread. Zero turns dispersion
off. The glTF baker maps positive dispersion to `20 / dispersion` for
transmissive volumes with a positive thickness factor. In a native
`.material` file, use `optics.solid_glass` and `optics.abbe_number`.

Use at least three bounces to see an emitter through a closed solid. The
tracer samples [Fresnel reflection and refraction](https://www.pbr-book.org/4ed/Reflection_Models/Specular_Reflection_and_Transmission),
including total internal reflection. Absorption coefficients are per metre.
The reference model assumes smooth interfaces. Direct light rays travel in
straight lines through tinted shadows, so the model does not focus caustics.
Depth, normal, motion and object ID still describe the opaque or masked
surface behind blended glass.

In real time, `Environment.GlassDispersion` splits white light in glass with an
Abbe number. It is off by default.

- With `LightTracing.Mode` set to `gfx.TracedFull`, a path takes one wavelength
  when it enters solid glass. The result settles to the spectral reference
  (`TestPathDispersion`: 3% apart over small blocks, 12% without dispersion).
- Otherwise a slab, that is glass with a `Thickness`, takes eight taps of the
  scene behind it instead of one, each bent by its own index. A slab only
  shifts what is behind it, so expect coloured edges and no rainbow. Set
  `Thickness` on solid glass too: tracing ignores it, and the raster view needs
  it to refract the scene at all.

At 1920 x 1080 on an RTX 3070 Ti, glass over a third of the picture cost
0.24 ms more in the raster view and 0.1 ms more when traced. Thin glass
(`LitThinGlass`) and flat sheets in traced views do not split light.

```sh
go run -tags trogon_rayquery ./cmd/rays -scene optics -abbe 14 -dispersion
```

Run the comparison from the renderer module. Both halves use the same
lighting, geometry and camera. RGB is on the left and spectral is on the right.

```sh
go run ./cmd/prism -width 880 -samples 1024 -abbe 18 -out prism.png
```

On Vulkan devices with hardware ray queries, add `-tags trogon_rayquery`
between `go run` and `./cmd/prism` to enable the native traversal path.

## Neural texture storage

Use the offline tool to bake a PNG or JPEG and inspect its decoded mips.
Both operations run on the CPU. Use `-linear` when encoding linear data.
By default the tool averages sRGB channels in linear light and stores alpha
as a linear channel. Its size report compares the complete encoded chain
with the raw RGBA8 levels.

```sh
go run ./cmd/neuraltex -in stone.png -out stone.tntc
go run ./cmd/neuraltex -in stone.tntc -out decoded.png
go run ./cmd/neuraltex -in stone.tntc -mip 2 -out mip2.png
```

Use `github.com/trogonengine/render/neuraltexture` during asset preparation.
`neuraltexture.Compress(tex)` accepts a `*gfx.TextureData` containing RGBA8
Unorm or sRGB mips. It trains a lossy autoencoder per texture and returns
a byte slice. Budget 532 bytes for the header and shared decoder plus 16 bytes
per 4×4 block at each mip. Small textures may grow.

Choose a decode path based on the device and the size of the asset.

- `r.UploadNeuralTexture(label, data)` expands the image on the CPU before upload.
  Use `neuraltexture.Decode(data)` to inspect the same result without a device.
- `r.UploadNeuralTextureGPU(label, data)` sends the encoded blocks to a desktop
  GPU. One full-screen pass reconstructs each resident mip. Call it between
  frames. The renderer accounts for the temporary storage buffer and skips
  oversized levels before upload. If the GPU path returns `gfx.ErrUnsupported`,
  the application can retry on the CPU. Ray coverage and automatic GI
  retain a CPU alpha plane or a lighting proxy when needed.
- `r.UploadNeuralBaseColor(label, data)` keeps the model and encoded blocks
  in a GPU storage buffer. The fragment shader reconstructs the texels it
  samples, wraps UVs and filters between mip levels in linear light.
  This saves memory at the cost of additional work per fragment. Use the
  handle as `Textures.BaseColor` on built-in PBR or unlit materials.
  Opaque, masked and blended materials can share one texture. Normal,
  metallic and roughness maps stay independent.

The first two paths create ordinary RGBA8 textures. The third uses a small
RGBA8 proxy for reflected color, indirect lighting and decal projectors.
Each proxy dimension is at most 128 texels and normally one quarter of the
retained texture dimension.

If any retained mip contains transparency, the renderer also reconstructs a
single-channel R8 texture at the retained resolution. Color, depth, shadows,
picking and motion vectors use the same hardware-filtered alpha. Ray tracing
keeps the highest retained alpha plane on the CPU. Completely opaque chains
skip the R8 allocation, even when the material uses a uniform opacity.

The renderer counts all three allocations against the texture budget and can
drop the largest mips. The following sizes are for a complete 512×512 chain.
They exclude driver overhead and any CPU copy. Small textures can grow.

| GPU representation | Bytes | Savings vs. RGBA8 |
| --- | ---: | ---: |
| RGBA8 | 1,398,100 | — |
| Encoded blocks and proxy | 415,620 | 70% |
| Encoded blocks, proxy and R8 alpha | 765,145 | 45% |

For a base map, try compressed sampling first and handle an
unsupported device separately from malformed input or an allocation error.

```go
tex, err := r.UploadNeuralBaseColor("stone", data)
if errors.Is(err, gfx.ErrUnsupported) {
    tex, err = r.UploadNeuralTextureGPU("stone", data)
}
if errors.Is(err, gfx.ErrUnsupported) {
    tex, err = r.UploadNeuralTexture("stone", data)
}
if err != nil {
    return err
}
material.Textures.BaseColor = tex
```

For foliage, set `material.Alpha = gfx.AlphaMask` and choose
`material.Params.AlphaCutoff` (default 0.5). For translucent surfaces, use
`gfx.AlphaBlend`. Both sorted and order-independent transparency support
compressed sampling. Call `r.PrewarmMaterials()` at a loading boundary to
compile material variants before drawing. Call `DestroyTexture` after
destroying the last material that uses the handle.

Alpha matches the decoded TNTC image. Compression is lossy, so inspect
cutout edges against the original before shipping. Use an RGBA8 path for
custom shaders, surface graphs, pre-lighting decal receivers, full-resolution
projectors or hardware anisotropic filtering of RGB.

For large square sRGB maps, use
`virtualtexture.FromNeuralTexture(data, tile, side, repeat)`. The cache borrows
the compressed payload. It reconstructs requested tiles and a one-texel
filter border as pages enter the physical atlas. Keep the payload immutable
while the cache is alive. `neuraltexture.Open` and `Decoder.SampleGrid` expose
the same partial decoding for custom streaming.

## Gaussian splats

Try the preview tool with its built-in trefoil, then load a scene. The camera
frames the visible cloud automatically. Yaw and pitch are in degrees, with Y up.
Use an output path for each angle you want to keep.

```sh
go run ./cmd/splats -out trefoil.png
go run ./cmd/splats -in point_cloud.ply -yaw 30 -pitch 12 -width 1280 -height 720 -out cloud.png
go run ./cmd/splats -in scene.splat -out scene.png
```

Use the matching loader in your game.

```go
cloud, err := render.DecodeSplat(data)
if err != nil {
    return err
}
if err := render.AppendGaussians(packet, cloud); err != nil {
    return err
}
```

Decode once, then append to each fresh packet. The 32-byte `.splat` record
contains little-endian float32 position and linear scale, sRGB RGBA8, and
four biased quaternion bytes in WXYZ order. You can also supply
`[]render.Gaussian` with linear RGB, opacity, and three standard deviations
in metres. The renderer projects each oriented covariance into a screen-space
ellipse, depth-tests it and blends back to front with other transparent
billboards.

For a [3D Gaussian Splatting point cloud](https://github.com/graphdeco-inria/gaussian-splatting/blob/main/scene/gaussian_model.py),
replace `DecodeSplat` with `DecodeGaussianPLY`. The loader accepts vertex-only
PLY 1.0 files in ASCII or binary, in either byte order, with float32 properties.
It reads position, log scale, WXYZ rotation, opacity logits and the three
`f_dc_*` values. The optional `f_rest_*` set must contain 9, 24 or 45 values.
The loader preserves source coordinates. Mesh PLYs and packed integer
variants require conversion first.

To author view-dependent color directly, set `Gaussian.SH` to 1, 4, 9 or
16 RGB coefficients ordered by degree and then by increasing order within
each degree. The renderer evaluates the [eye-to-point direction](https://github.com/graphdeco-inria/gaussian-splatting/blob/main/gaussian_renderer/__init__.py)
for each visible splat in each perspective view. Orthographic views use the
parallel camera direction. The decoded sRGB color becomes linear before
multiplication by `Gaussian.Color`. Use white RGB for an untinted cloud.
For a large stationary scene, append once and use `render.NewScene` with
`Scene.UpdateFrame` and `Renderer.RenderScene` to reuse the coefficient arrays.

Run the GPU checks for PQ, UI brightness, splats, aperture sampling, spectral
transport, neural mip reconstruction, picking, shadows and motion with the
following command.

```sh
GOD3_GFX_BACKEND=vulkan go test -count=1 -v -run 'TestVulkanSurfaceLevels|TestHighEndPixels|TestSpectral|TestReferenceGlass|TestGaussianTwoViews|TestNeuralGPU|TestResidentNeural' .
```
