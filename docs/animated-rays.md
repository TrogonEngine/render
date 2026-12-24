# Animated geometry in ray tracing

Enable ray tracing with `gfx.Environment.RayTracing` when using packet settings,
the High preset, or the Default preset with hardware queries requested.
Skinned meshes and active morph targets use the same frame palettes and
packed morph weights as the main draw. The compute shader traces sun
shadows, ambient occlusion and reflections against the resulting triangles.

## Rough reflections and glass

At roughness up to 0.05 a mirror sends one ray per half-resolution cell.
Between 0.05 and 0.25 the integrator samples two visible GGX microfacets.
It uses four from 0.25 to 0.75, then relies on filtered environment lighting.
Rays that miss preserve the environment contribution. The material pass
applies Fresnel once. Each ray can intersect up to 24 transparent surfaces
and follow one additional specular segment.

A solid pane samples the previous HDR snapshot at its refracted exit point.
A clear pane uses four depth-tested taps. Rough panes add four bilinear
samples as the projected cone grows, up to a radius of eight pixels.
The renderer tests each tap against opaque depth before applying absorption.
Overlapping panes use the ordered snapshots, so the front pane filters the
rear pane. Off-screen samples use the environment.

## Geometry and lifetime

The background worker builds an object-space bounding volume hierarchy
(BVH) for each submesh. Both traversal paths apply the material's
alpha cutoff after interpolating UVs in primitive order. They multiply the
bilinearly sampled alpha at the finest resident mip by material and instance
alpha. The engine retains non-opaque alpha planes for RGBA8, BGRA8, BC1,
BC3 and engine-baked BC7 textures.

Blended surfaces transmit a fraction of sunlight and ambient light. Mirror
rays composite reflected layers front to back, leaving the uncovered fraction
for environment lighting. A primary ray skips blends to find the surface
that wrote depth. Each ray processes up to 24 intersections, counting both
sides of closed meshes. This models opacity without bending secondary rays.
Built-in wind uses the raster world-space field after morphs and skinning.
Each wind-driven placement has its own pose because its location affects
the displacement. Use `OceanConfig.RayTracing` to include the wave surface.
For custom motion, use a [deformation stream](deformation-stream.md) to
share one mesh update across raster, GI and rays.

The portable path applies morphs before skinning and transforms the
normals on the CPU. It refits the tree from the
leaves up and derives world-space bounds from the refitted root. Rigid meshes
and unweighted morphs use the original geometry when no skin is present.

Instances sharing the same mesh, submesh, palette and active morph range
reuse one refit within the frame. Consecutive parts of one pose also share
vertex processing.

Portable traversal remembers the first 1,024 unique pose slots from the
last successful upload. A slot can reuse its local bounds, packed nodes
and triangles when its mesh, submesh, palette, morph range, buffer offsets,
joint matrices and packed morph weights still match. Moving an instance
without wind only changes the top-level bounds and shader records.
Keep packet order stable to maximize reuse. Additional slots still render.

Animated geometry follows the rigid prefix in each buffer. The renderer
combines nearby changes into at most eight writes per tail. Buffer growth
restores the rigid prefix and all affected poses. A failed upload, changed
mesh layout or switch back from hardware traversal forces a fresh update.

Run `go test -run '^$' -bench '^BenchmarkPortableRayPoses$' -benchmem .`
to measure CPU preparation and BLAS upload bytes for 32 skinned instances
with zero, one or all palettes moving. This uses the null device and
excludes rasterization, GPU execution and display time.

## Limits and fallback

The renderer sizes the node and triangle buffers from device storage and
address limits. It checks new allocations against the configured VRAM
budget and reported heap headroom. Existing allocations remain usable
under pressure. When doubling a buffer would consume too much memory, the
renderer requests only the bytes required by the current scene. CPU
deformation reuses one temporary vertex array across successive poses.
Each array must fit the storage limit. Excess workgroup counts select the
CPU path. Over-budget or non-finite geometry selects rasterization for
that frame. The renderer logs the first fallback and retries next frame.
The raster joint limit still applies to both paths.

The renderer also keeps rest vertices, skin influences, quantized deltas,
triangle indices and the original tree for each animated mesh until
destruction. Set `Config.DisableRayTracing` when the application only needs
rasterization to avoid building and retaining these structures.

## Vulkan ray queries

By default the compute shader walks the BVH. To try native traversal,
build with `-tags trogon_rayquery`, select Vulkan and pass
`render.Config{HardwareRayQueries: true}` to `render.New`. Both the window
and headless device request the optional feature in tagged builds.
Set `packet.Environment.RayTracing = true` when using no preset. When a
preset is active, select High. After rendering a settled frame, check
`r.HardwareRayQueriesActive()` to see which path ran.

Both paths share shading, primitive order and geometry exclusions. On
Vulkan a compute pass reads the raster vertex, palette and morph buffers.
It shares the raster morph decoder, skinning functions and wind field,
then writes positions and packed normals in the submesh’s triangle order.
The ray shader and acceleration structure builder use this buffer directly.
No CPU vertex readback or portable node upload is required. A device
without support for this buffer or shader uses CPU deformation.
The GPU builds one bottom-level structure (BLAS) per unique geometry
and a top-level structure (TLAS) for its instances.

| Scene change | GPU work |
| --- | --- |
| Camera, material or identical pose | Reuse the entire scene when placements and positions match |
| Instance transforms only | Refit the TLAS and reuse all BLASes |
| Changed joints or weights in one existing pose | Recompute its corners, refit its BLAS and update the TLAS |
| Different instance count | Build a new TLAS and share unchanged BLASes |
| New mesh, submesh, palette or active morph range | Build the newly identified geometry |

The GPU path compares the last joint matrices and packed morph descriptors
even when their packet indices stay the same. Unchanged poses skip compute
unless the output was reallocated or their triangle offsets moved. The CPU
fallback compares positions instead.
Refits write to separate allocations so frames in flight can continue to
read their own scene. The build runs on the rendering queue before the ray
pass. Temporary buffers and source structures retire at the build fence.
Disabling tracing or destroying a participating mesh retires the cached
scene. Changing the list of visible instances can still reuse surviving
geometry as long as its mesh handles stay alive.

For stable retained scenes, sparse Vulkan updates upload a 64-byte record
for each changed placement. The GPU copies unchanged runs from the old
buffer. Refitting a shared BLAS updates every referencing placement because
the destination has a new address. Dense changes and devices without this
operation use the full placement array.

Read `r.RayBuildStats()` after rendering. `Built`, `Refit` and `Reused`
count requested BLAS operations. `SceneReused` also indicates that no
TLAS work was needed. All fields are zero when native tracing is inactive.

An unsupported adapter or pipeline selects portable traversal. Recoverable
build errors reconstruct the portable tree for the current frame. If its
pose exceeds the portable budget the renderer falls back to rasterization.
Device loss aborts the frame. The [room demo](../dynamicgi/README.md)
checks for active hardware traversal when explicitly requested.

To time completed updates on a Vulkan device, run the benchmark in the
render module. It waits for the GPU after each update to measure the
whole operation. The normal rendering path queues the work without that
wait. Pass timestamps from `ProfileFrame` exclude the separate build.

```sh
GOD3_GFX_BACKEND=vulkan go test -tags trogon_rayquery -run '^$' -bench '^BenchmarkRaySceneUpdate$' -benchtime=100x -count=5 -benchmem ./wgpu
```
