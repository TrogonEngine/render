# Built-in shader modules

## Vulkan

Both headless and windowed Vulkan devices take the same path for the
renderer’s embedded graphics and compute programs. The pipeline cache
expands includes, selects a feature variant and sends the result to
[`CreateBuiltinShader`](../wgpu/spirv.go). It validates WGSL and compiles
it with [Trogon Shader](https://github.com/TrogonEngine/shader) in Go.
The GPU module receives SPIR-V words only. A compilation failure identifies
the shader and propagates back to the caller. The renderer owns
each module until its last variant is retired.

The compiler targets SPIR-V 1.0, retains index checks and workgroup
initialization, and uses portable implementations for optional packed
dot products. Vulkan flips Y with the viewport. Graphics and compute
share these settings, including the meshlet and ray tracing passes.

The GPU backend uses WGSL reflection to check user programs against their
pipeline layouts. Project shaders, particle functions supplied by a game
and all hot reloads keep those checks, even if the name matches a built-in
program. A built-in can include only embedded files. GLES, software and web
devices continue to receive WGSL.

## Direct3D 12 and Metal

Both backends default to WGSL. Set `TROGON_CROSS_SPIRV=1` before opening
a headless device or adopting the window device to try SPIR-V for built-ins.
The setting stays with the device during background compilation and rebuilds.
`Device.BuiltinSPIRV()` reports whether the device uses this policy for
eligible modules. Unset the variable to restore the default on the next run.

The [compiler](../internal/builtinshader/compile.go) keeps the original
coordinate system and leaves point size to the pipeline. The GPU backend
reads the SPIR-V into Trogon Shader's intermediate representation. At
pipeline creation it knows the binding layout and can assign Direct3D
registers or Metal resource slots. Direct3D 12 uses HLSL and FXC. Metal
builds a library from MSL. The renderer supplies neither prebuilt DXIL
nor prebuilt Metal libraries.

Sparse morphs use the number of set bits below a vertex in a 32-bit
mask to locate its delta. The pinned SPIR-V reader rejects `OpBitCount`.
For Direct3D 12 and Metal the [compiler pass](../internal/builtinshader/bitcount.go)
expands each unsigned 32-bit scalar count into shifts, masks and integer
arithmetic. The arithmetic sums adjacent bits in parallel and combines
the four byte totals. Vulkan retains the native instruction. Signed and
vector counts would still select WGSL. A compile error is reported to
the caller.

`GOGPU_DX12_DXIL=1` selects a separate experimental GPU compiler.
That switch disables the SPIR-V translation path for Direct3D 12.
The native qualification suite leaves it off to exercise HLSL and FXC.

### Portable compilation check

`TestBuiltinShaderTargets` expands the registered graphics programs, their
feature combinations, virtual materials, skinning and morphs. It also covers
culling, the depth pyramid, page feedback, particle simulation, light
ranking, clustering, real-time
ray tracing and offline reference tracing. It validates the WGSL, checks that both
backends receive the same input and parses the SPIR-V with the GPU
backend's coordinate convention. It checks binding slots, address spaces,
entry names, stages and compute workgroup sizes, then generates HLSL
for Shader Model 5.1 and Metal Shading Language 3.2. Compute stages
also run through the default WGSL path.

`TestDXILTargets` compiles the built-ins for Shader Models 6.0 and 6.5,
the lower and upper limits of the GPU library's direct DXIL path.
`TestProbeShaderTargets` checks HLSL, MSL and both DXIL versions for GI
probe updates, tree construction, refits and skinning. The DXIL check
validates the container and bitcode locally. The platform compilers,
driver acceptance and rendered pixels still need native testing.

```sh
go test -count=1 -v -run '^Test(BuiltinShaderTargets|DXILTargets|ProbeShaderTargets|DesktopCompute.*|DesktopPageFeedback)$' . ./dynamicgi
```

For an additional check, set `TROGON_DXC_DIR` to the absolute directory
containing Microsoft's `dxc` and `dxv` executables and rerun the command.
The tests compile each generated HLSL entry point with DXC at Shader
Model 6.0 and pass each directly generated DXIL container to DXV.
For example, the local bitcode reader accepted the GI shader's vector
remainder operations while DXV rejected them. The shader now wraps the
two texture coordinates separately. The native Windows suite still
needs to check FXC at Shader Model 5.1 and execute the pipelines.

Run the [native qualification suite](../cmd/qualify/README.md) on
physical hardware to test all four compute features. The Python
diagnostic below checks just the built-in image and bit-count shaders.

## Sharing built-in graphics modules

A module contains all entry points in its WGSL. For example, sky capture,
specular prefiltering and irradiance use three fragment entry points from
`env.wgsl`. Each keeps its own pipeline and bindings. One renderer can
compile their common module once, on either the WGSL or SPIR-V path.

The [cache](../builtin_modules.go) compares the complete source after
expanding includes and selecting features. Concurrent requests for that
source share a compile. A failed compile can be retried. Reloading a
program creates a private WGSL module and leaves other users of the
original module alone. Closing the renderer releases each module once,
including a module that finishes compiling during shutdown.

With the default settings and no extra output formats,
[`TestBuiltinModuleReuse`](../builtin_modules_test.go) counted 26 pipelines
and 23 named variants. Sharing reduced shader creation calls from 23 to
15 for those same pipelines. The cache retains the matching source
strings, 217,605 bytes of WGSL in this configuration. The test counts
device calls using the null backend. Startup time and frame time depend
on the driver and its pipeline cache.

## Checks

Run from the render module with Go 1.27 or later.

```sh
export CGO_ENABLED=0 GOWORK=off
go test -count=1 -v -run '^Test(BuiltinModuleReuse|ConcurrentBuiltinModules|SharedModuleReload|RetryBuiltinModule|CloseDuringBuiltinCompile)$' .
go test -count=1 -run 'Test(BuiltinShaderOrigin|CompileSPIRV|BuiltinSPIRVError|NativeBuiltinSelection|CrossBitCount|BuiltinShaderTargets)$' . ./wgpu
GOD3_GFX_BACKEND=vulkan go test -count=1 -v -run 'Test(VulkanBuiltinParity|VulkanCrossBitCount|AntiAliasingImage)$' . ./wgpu
```

Run the matching native test on Windows (PowerShell) or macOS (shell).

```powershell
$env:GOD3_GFX_BACKEND = 'dx12'
go test -count=1 -v -run '^TestDX12(BuiltinParity|CrossBitCount)$' . ./wgpu
```

```sh
GOD3_GFX_BACKEND=metal go test -count=1 -v -run '^TestMetal(BuiltinParity|CrossBitCount)$' . ./wgpu
```

The `CrossBitCount` tests dispatch a compute shader over 65,600 masks.
Each result must match Go’s `bits.OnesCount32` for the whole word and
the bits below the vertex. The Vulkan check runs the same SPIR-V words
as Direct3D 12 and Metal. It passed on Mesa lavapipe. On Windows and
macOS the tests also exercise the platform shader compilers.

Each parity test enables the path internally and draws a lit triangle
with meshlet culling on the same adapter twice. One run supplies WGSL to the GPU module and the other
supplies SPIR-V. The test checks that the compute pass ran, the triangle
is visible and every output byte matches. Selecting a backend explicitly
makes a missing adapter an error. A software Vulkan driver such as Mesa
lavapipe can run this check. Use the
[Waterworks measurements](../GETTING_STARTED.md#native-gpu-roadmap) on a physical
device to compare frame times.

## Linux checks on 2026-12-16

`TestVulkanBuiltinParity` passed on Mesa lavapipe 26.2.8 and a GeForce
RTX 3070 Ti with NVIDIA driver 620.85.02. The following checks used a Go
workspace containing this render checkout, [SDK b263ee3](https://github.com/TrogonEngine/trogon/commit/b263ee3dc69e7e8cbf221ae9e3023a492b17bd8c)
and [Waterworks d790fa8](https://github.com/TrogonEngine/waterworks/commit/d790fa81d2bb450fabe982ee9e81009c5e123b46).

```sh
export GOWORK="$PWD/go.work" CGO_ENABLED=0 GOGPU_GRAPHICS_API=vulkan
(cd trogon && GOD3_GFX_BACKEND=vulkan xvfb-run -a go test -count=1 -v \
    ./cmd/internal/integration -run '^TestVulkanWindowMatchesHeadless$')
(cd waterworks && GOD3_GOLDEN_BACKENDS=vulkan go test -count=1 -v \
    ./cmd/headless -run '^TestGoldenStoreMeshletCulling$')
```

On both drivers, the Xvfb window and headless device reported the same
limits and feature mask (`0x31`). Both culled 95.3% of 42,074 meshlets in
aisle 6. Occlusion removed 92.6% of the meshlets within the frustum.
Enabling occlusion left every pixel of the 1280 × 720 image unchanged.

### Waterworks traversal

For each build, use the workspace above with the desired render checkout.
The baseline was [Render 139ff36](https://github.com/TrogonEngine/render/commit/139ff36c0e8b6edc59381e1ee89631848d232e60).
Both builds used Go 1.27.0 on Linux amd64 and the same SDK, Waterworks
and platform sources. The new build includes the GPU and Shader updates.
The tests used a private Xvfb window with NVIDIA Vulkan. Audio had no
physical output. Each run warmed the menu for ten seconds, then traversed
the five rooms and analyzed the sample.

```sh
cd waterworks
run=$(mktemp -d)
go build -tags dev -o "$run/game" ./cmd/game
export HOME="$run" XDG_CONFIG_HOME="$run/config" XDG_DATA_HOME="$run/data"
export XDG_CACHE_HOME="$run/cache" XDG_STATE_HOME="$run/state"
export PULSE_SERVER="unix:$run/no-audio"
xvfb-run -a -s '-screen 0 1920x1080x24 -nolisten tcp' "$run/game" \
    -platform x11 -bench=refgame.r5.find -preset Default
```

The table lists all six traversals in execution order. The interval
measures the time between updates after presentation. Each row reports
the 99th percentile over that traversal at 1920 × 1080 with 4× MSAA.

| Render | Images | Draws p99 | Interval p99 (ms) | Session ticks | Final state hash |
| --- | ---: | ---: | ---: | ---: | --- |
| Baseline | 623 | 152 | 57.906 | 1728 | `7f0ba2052ea29e6a` |
| M11 | 618 | 152 | 59.275 | 1729 | `c082798baef32db5` |
| M11 | 536 | 152 | 239.838 | 1727 | `630d8ddfc4e0bb8c` |
| Baseline | 606 | 153 | 59.372 | 1727 | `630d8ddfc4e0bb8c` |
| Baseline | 625 | 151 | 57.136 | 1727 | `630d8ddfc4e0bb8c` |
| M11 | 626 | 156 | 57.722 | 1728 | `7f0ba2052ea29e6a` |

Median p99 draws stayed at 152. Median p99 interval rose from 57.906 ms
to 59.275 ms (+2.4%). The 239.838 ms run overlapped parallel builds on
the host. This virtual display sample leaves the frame time target open.
Compare again on an idle desktop with a physical display before claiming
a performance improvement. These runs used the M11 shader and semaphore
changes before the final limit and allocation recovery edits.

## Collect native parity evidence offline

From the Render checkout, build a diagnostic archive for each host. Python 3.11 or newer and the Go toolchain are required on the build machine.

```sh
python3 validation/native.py --build windows-amd64 windows-amd64.zip
python3 validation/native.py --build darwin-arm64 darwin-arm64.zip
python3 validation/native.py --build linux-amd64 linux-amd64.zip
```

Transfer the archive through a trusted channel. Compare its SHA-256 digest with the one printed by the build machine, extract it on the matching OS and run `python3 native.py results` from the extracted directory. Use a new output directory for every run. The host needs Python 3.11 or newer and a working graphics driver. No Go installation is needed. On Unix, extract with a tool that preserves executable permissions.

The runner checks both executables, verifies that the named tests ran on the same adapter, and records two images, the native compiler and bit-count logs, and a JSON report. The default check rejects CPU and virtual adapters. Use `--diagnostic` for software drivers. A pass checks shader output on this adapter. Display latency, graphics debugger messages and long-running memory stability require separate measurements.

### Check results on the build machine

Keep the original ZIP and its trusted digest. Ask the tester for the entire results directory. From the Render checkout run the following command, replacing the paths with the original archive and returned evidence.

```sh
python3 -B validation/check_results.py windows-amd64.zip results
```

The checker runs on Linux, macOS or Windows without extracting or executing the archived programs. It verifies the archived file digests against the manifest and compares the manifest with the report. It also checks the host OS, both named test passes, agreement on backend and adapter, and both PNG files against the reported digests. Add `--diagnostic` only to review a run explicitly collected in diagnostic mode. Such a run cannot pass the hardware check.

A successful check reports the archive SHA-256 and the observed adapter. Compare that digest with the one recorded when building. These checks catch inconsistent evidence. They cannot authenticate a remote tester or independently establish that a physical machine executed the tests.
