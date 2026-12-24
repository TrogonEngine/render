# Render pass limits

The renderer checks the limits granted to the device. Inspect them with
`Renderer.Caps().Limits`. A limit failure wraps `gfx.ErrUnsupported` and names
the resource or pass. An allocation can still fail if a device has too
little free memory.

## Device selection

Before Studio starts, the window checks the driver blocklist and the core
limits granted to the window device. This runs on the first draw callback,
while it is still possible to reopen the window on software. Headless
devices check both the adapter request and the granted limits. Both paths
report the adapter name and every missing core limit. An absent optional
extension such as `MaxNonSamplerBindings` does not trigger a retry.

Automatic selection can retry on software once. The window's or device's
`FellBack()` retains the original error. Selecting an explicit backend
(`GOGPU_GRAPHICS_API` for windows or `wgpu.Config.Backend` for headless)
or setting `NoFallback` returns the error immediately. `IgnoreBlocklist`
only disables the driver rules. The limit checks still apply.

## Setup and pipeline creation

- Before allocating shared targets, `render.New` checks the shadow atlas,
  probe cubes, frame uniform and target bucket. Reduce `ShadowSize` or
  `ProbeSize` if a requested texture exceeds `MaxTextureDimension2D`.
- The GPU backend checks texture dimensions, layer and mip counts, buffer
  sizes, binding ranges and alignment. A binding with size zero covers the
  remaining bytes after its offset.
- Graphics and compute pipelines count resources across every bind group,
  separately for vertex, fragment and compute visibility. This includes
  the extra vertex visibility of fragment storage on Metal. Graphics
  pipelines also check vertex buffers, attribute locations, stride and
  colour attachment limits.
- Built-in compute passes check workgroup sizes when first needed. The
  backend checks direct dispatch dimensions before encoding a dispatch.
  Shader validation and the driver handle shader internals and indirect
  dispatch data.

## Resizing and recovery

For offscreen, surface and panel views, the last bucket ends at the
texture limit. If rounding or keeping the previous allocation would
exceed a compute limit, the renderer tries the exact requested dimensions.
A limit failure leaves the prior targets in place. A failed allocation
clears partial targets so a subsequent frame can retry.

A raster view allocates no ray result buffer until it first uses ray
tracing. A trace uses 12 bytes per half-resolution cell, rounding both
dimensions of the scaled scene up. The occlusion pyramid needs four bytes
per texel across its levels. Each buffer must fit both `MaxBufferSize`
and `MaxStorageBufferBindingSize`. Reducing the scene resolution can make
them fit while preserving the output size. Batches too large for meshlet
culling draw directly.

## Check

Run from the render module. The first two test commands cover the software and
null devices. The last command requires a Vulkan adapter or software Vulkan.

```sh
export CGO_ENABLED=0 GOWORK=off
go test -count=1 -run '^Test(WindowDevicePreflight|GrantedLimitsFallback|GrantedCapabilities)$' ./window ./wgpu
go test -count=1 -run 'Test(Pass|SharedPass|ViewLimit|RayTraceLimits|FailedTarget|ComputePass|PyramidCapacity|CullOutput|ClusterCullingOverflow)' . ./wgpu
GOD3_GFX_BACKEND=vulkan go test -count=1 -v -run '^TestPass' ./wgpu
```
