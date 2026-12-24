# Rendering large object populations

Keep distant objects out of the frame packet where possible. Instancing reduces draw calls, but each submitted instance still costs CPU work for bounds, level selection, grouping and packing. A single draw can still submit millions of triangles.

## Choose a strategy

| Content | Practical approach |
| --- | --- |
| Fixed scenery spread across a large world | Build a StaticBatch per loaded area. Query its bounding volume hierarchy when assembling the frame. |
| Distant forest, village or district | Use a StaticCell with progressively simpler groups of instances. Supply authored landmarks or generate clusters from vegetation. |
| Existing large scene with stable packet order | Enable AutoInstanceIndex to build an index in the renderer. Extraction still emits all instances. |
| Dense room where most props are visible | Use ordinary instances and shared mesh and material handles. Reuse the packet's slice capacity. |
| Dropped items that can be picked up or thrown | Use the campaign's regional query or live entities. Keep changing transforms in the ordinary packet. |
| Many variations of a model | Use Instance.Color for tints when possible. Distinct material handles create different draw groups. |
| Large detailed models | Supply simplified mesh levels and meshlets for GPU visibility tests. Measure triangles, shadows and pixel cost as well as draw count. |
| Decorative clutter | Where visually acceptable, use a material with NoCastShadows. Separate it from essential shadow casters so a whole area of tiny objects can be rejected. |

## Automatic indexing for existing scenes

Set `render.Config{AutoInstanceIndex: true}` when creating the renderer or its plugin. This works with ordinary frame packets. The renderer watches for at least 2,048 instances and a quarter of the packet rejected as off-camera rigid single-level meshes. On another qualifying frame, the render thread copies those candidates' bounds and identifying fields. A background worker partitions that snapshot while rendering continues. Only one build can run at a time.

Each frame the renderer checks potentially skipped slots against the original mesh, submesh, material, palette and transform. A moved, reordered or replaced prop goes through normal processing immediately. Changing the camera rechecks intersecting leaves. Picking IDs and packet order stay intact. Shadow casters, room captures and multiple views retain their ordinary visibility rules. The renderer drops ineffective indices and waits at least 120 eligible frames between build attempts.

This still scans the packet and uses extra memory for the snapshot. For a world that already streams independent regions, build the batches below at region load time instead. Avoid enabling both approaches for rapidly changing packets.

## Use the optional static index

The index is for callers assembling a `gfx.FramePacket` with a concrete `*render.Renderer`. Build it on the render thread after creating meshes and materials. The renderer copies the instances, partitions their world bounds and stores leaves of up to 16 objects. Keep the returned batch for subsequent frames.

```go
// At area load
scenery, err := r.NewStaticBatch(props)
if err != nil {
    return err
}
```

```go
// Each frame, after setting the views, lights, probes and environment
packet.Instances = append(packet.Instances[:0], moving...)
if err := r.AppendStatic(packet, scenery); err != nil {
    return err
}
return r.Render(packet)
```

Append each visible area once. If another system already populated the packet, preserve its instances and append only the missing sets. Exclude the same static props from per-entity extraction to avoid duplicate draws. The automatic renderer index operates after extraction.

For a moving origin, build each area's batch in local coordinates. Call `r.AppendStaticAt(packet, scenery, offset)` with the area's translation relative to the current origin. The renderer shifts the query and translates only the returned instances. The tree, the packet's camera and previously appended objects stay unchanged.

For a streamed area with a fixed draw distance, pass the inclusive bounds of the active region to `AppendStaticRange`. The hierarchy rejects whole subtrees before copying their instances. The bounds test uses translated instance origins in packet coordinates. Allow overlap for large crowns, buildings and shadows. This explicit range also applies to probes, shadow passes and multiple views.

```go
lo := mgl32.Vec3{-500, -100, -720}
hi := mgl32.Vec3{500, 2500, 32}
if err := r.AppendStaticRange(packet, scenery, offset, lo, hi); err != nil {
    return err
}
```

The additional range index costs 32 bytes per tree node. To measure CPU costs in the renderer checkout, run `go test -run '^$' -bench 'StaticBatchWindow|PrepareForest' -benchmem -cpu=1 .`. The benchmarks exercise a static window query and instance preparation separately.

To use a custom material, include its registered shader name in `render.Config.RigidShaders` when creating the renderer. Only opt in if the vertex program keeps geometry within the original transformed bounds, including after shader reloads. A shader that displaces vertices outside them can make objects disappear near the screen edge.

Provide stable `Entity` values for picking because the packet order can change with visibility. Rebuild affected areas when their transforms, colors, handles or geometry change. Keep GPU assets alive and recreate the batch on renderer replacement. Rendering a prebuilt batch saves per-frame work at the cost of a copy and a tree in memory. Splitting the world into independently loaded areas also bounds rebuild cost.

## Streamed cells and distant detail

For a route divided into equal-length strips, use the same window for terrain and its attached scenery. The side of a strip nearest the camera can remain visible after the origin has crossed the draw boundary.

```go
window := render.StripWindow{Size: 32, Behind: 185, Ahead: 185, Prefetch: 1}
span := window.At(distance)
```

Keep the inclusive range `span.First` through `span.Last` loaded. Submit the terrain meshes and cell placements from `span.DrawFirst` through `span.DrawLast`. Keep route distances in double precision until computing the translation for each strip. For forward travel, `window.ForwardLimit(lastLoadedIndex)` gives a conservative stopping point while the next strip loads. Choose the rear coverage to include side views and the end of the detail fade. Extend the distant terrain and any water depth samples behind the route origin as well.

Use one `StaticCell` per independently replaceable area. Prepare its instances in local coordinates. A distant level can use entirely different meshes and materials, including a single mesh representing a district. Each level replaces the entire cell. Include landmarks that must remain visible in every level.

For a forest, `ClusterFoliage` groups centred crowns on a 3D grid and averages their tints. Supply crowns whose scale represents their radius, plus a unit-sized replacement crown mesh. Exclude trunks, terrain, interactive objects and anything that needs its own picking ID. The function uses only CPU data and can run on the loading worker.

```go
groups, err := render.ClusterFoliage(crowns, 10, canopyMesh, leafMaterial)
if err != nil {
    return err
}
// On the render thread, after uploading the shared assets.
cell, err := r.NewStaticCell(full,
    render.CellLOD{Near: 35, Far: 45, Instances: simplified},
    render.CellLOD{Near: 100, Far: 115, Instances: groups},
)
if err != nil {
    return err
}
placements = append(placements, render.CellPlacement{Cell: cell, Offset: origin})
```

Pass only nonempty distant levels. Use `r.NewStaticCell(nil)` for an empty area. Each frame, set the views, lighting and environment, update the placements relative to the current origin and call `stats, err := r.AppendCells(packet, placements)` once. Existing instances stay in the packet. The returned counts describe full, reduced and culled cells and the number of source and appended instances before ordinary mesh culling.

The nearest active camera controls detail using its distance to the full cell's bounding box. In the example, moving out past 45 units selects the simplified trees. Returning below 35 restores full detail. Equal thresholds make selection independent of travel history. By default the change is discrete. Multiple views share the finest requested representation. Probes, ray tracing and the High preset retain full detail. Shadow-casting cells also retain full detail under shadow lighting by default. Set `cell.ShadowLOD = true` if the replacement meshes carry appropriate shadow materials. The selected levels then drive the shadow maps too, including off-camera casters. Keep the final fade well beyond the shadow distance for low sun angles.

For a continuous transition, set `CrossFade: true` on the incoming level and use a nonzero interval. Both models render inside that interval with complementary pixel masks. The blend depends only on distance, so travel direction and saved camera history make no difference. A final empty level such as `render.CellLOD{Near: 142, Far: 166, CrossFade: true}` retires the scenery. Budget for both levels during overlaps. Thin features can show a fine grain.

For single objects such as trees, `BakeImpostor` makes the last level from the object itself. See [impostors](docs/impostors.md).

### Independent transitions in a large cell

Set `cell.PivotLOD = true` and `CrossFade: true` on the first incoming level to transition trees independently. Use the same translation for a tree's trunk, foliage and replacement. The level arrays can have different lengths and orders. A detail without a replacement, such as grass, fades to empty space. An empty final level also works as the first transition. Leave the option off for grouped proxies that represent many different origins.

The renderer uses the nearest active eye in three dimensions. It checks the origin bounds of each spatial subtree, copies or skips whole ranges, and calculates individual weights only in leaves that intersect the transition band. No pairing table is required. The ordinary cell blend sets a lower bound on the transition for meshes whose origins lie outside the cell's geometry. `Level()` and cell counts continue to describe the cell-wide selection. Subsequent levels, probe and ray-tracing fallbacks, and the `ShadowLOD` setting keep their usual behaviour.

Run `go test -run '^$' -bench '^BenchmarkPivotLOD$' -benchmem -cpu=1 .` to compare the two modes. The benchmark places 16,384 tree origins in one shadow-casting cell with four parts per tree and one distant proxy. The null device measures packet preparation and draw submission. A separate GPU measurement is needed for rasterization cost.

### Sample coverage

With `Config.SampleCoverage` enabled and 4× MSAA active, built-in lit materials split the four samples between detail levels. Halfway through a transition each model receives two samples per pixel. Between quarter steps only one sample changes hands across neighbouring pixels. The renderer estimates the alpha at each sample using screen-space derivatives and intersects the cutout with the transition mask. It shades once per fragment. Differing silhouettes can still reveal the background.

Custom materials can include `coverage.wgsl` after `mesh.wgsl`. Pass `VSIn.fade` through a flat float varying. Compute all implicit texture derivatives before discarding. For example, a masked unlit shader can use this fragment stage.

```wgsl
@fragment fn fs_main(v: Out) ->
#ifdef TROGON_SAMPLE_COVERAGE
    CoveredColor {
#else
    @location(0) vec4<f32> {
#endif
    let texel = textureSample(base_color_tex, material_sampler, v.uv);
    let cutout = cutout_coverage(texel.a, material.alpha.x);
    let mask = cutout & cell_coverage(v.clip.xy, v.fade);
    if mask == 0u { discard; }
    return covered_color(texel.rgb, mask);
}
```

The renderer defines `TROGON_SAMPLE_COVERAGE` only for enabled four-sample pipelines. It reserves no material feature bit. Each additional module counts toward `MaxVariants`. Single-sample passes, including depth, picking and shadow maps, retain the pixel test. Effects that read that depth can still show fine grain. For a custom shader that uses only the pixel test, call `if (cell_hidden(v.clip.xy, v.fade)) { discard; }` after texture sampling.

Use `cell.Replace(updated)` to discard obsolete distant meshes after an edit. Supply new levels to `Replace` when ready. A failed replacement keeps the last valid geometry. Only that cell's indices change. Remove a placement to unload a cell and release unshared GPU assets after their final use. The renderer never edits the simulation, collision geometry or source instances. Generated clusters have no per-tree identity. Keep interactive props in a separate packet list.

## What runs automatically

- For at least 64 instances, one view and no room probes, the built-in renderer tests eligible rigid instances against the camera before grouping. It keeps potential shadow casters for lights. Undeclared custom vertex programs, skinned geometry and meshlet levels follow their existing paths. Set `render.Config.NoInstanceCulling` to turn off early rejection and static tree traversal.
- Static batches append all their records for multiple views, probe captures, ray tracing, the High preset, disabled early rejection, or shadows when a member casts. These passes may need off-camera geometry. The ordinary renderer can still filter camera draws separately. Set the final lighting and camera before calling AppendStatic.
- One mesh uses a short list for up to eight draw groups, then a lookup table for further variants. Sorting preserves packet order within each group. Mesh, submesh, level, material and mirrored winding determine the group.
- The renderer compares packed records while forming batches. Unchanged instance buffers need no upload. One changed record in a stable order costs 100 bytes (including independent fade and morph fields). The renderer skips up to seven of the largest unchanged gaps of at least 4 KiB, limiting updates to eight writes per frame. Billboards refresh their range every frame. A failed write invalidates the mirror so the next update retries all active records.

## CPU measurements

Linux amd64, Intel Core i7-12700, Go 1.27.1, one Go execution thread. Median of three runs on the null device. These timings exclude GPU execution, scene extraction, simulation and asset loading. The two prop tests use the same triangle mesh, one camera, no shadow maps and no probes. The sparse scene interleaves the distant props with the visible ones. The static test includes assembling the candidates from the tree. The ordinary test starts with a populated packet.

| Frame preparation for 100,000 props | Prior renderer | Current ordinary packet | Current static batch |
| --- | ---: | ---: | ---: |
| 1,000 in view | 9.805 ms | 5.230 ms | 0.083 ms |
| All in view | 9.807 ms | 7.170 ms | 7.952 ms |

In the original 96-byte benchmark the index delivered 1,000 candidates. The packed records occupied 96,000 bytes, down from 9,600,000. Both current paths allocated zero bytes per steady frame in these tests. Building that static batch once took 61.7 ms and allocated 27.2 MB including temporary work. Avoid rebuilding it in a frame loop.

For 16,384 instances sharing one mesh with 4,096 material handles, grouping alone fell from 42.44 ms to 0.452 ms. With eight variants it rose from 0.118 ms to 0.125 ms. This test isolates lookup and sorting. Unique materials still cost draw calls. The existing mixed frame benchmark with 10,000 instances and random materials fell from 2.010 ms to 1.529 ms.

In a separate paired run of the sparse scene with the same processor and null backend, enabling AutoInstanceIndex reduced median frame preparation from 5.747 ms to 1.077 ms. Both paths allocated zero bytes per warmed frame. This excludes the initial snapshot and tree construction. The prebuilt region approach above can also avoid the per-slot checks.

The cell benchmark uses 25 visible distant cells of 4,096 triangle instances, four mesh handles, and a single replacement mesh. The 8-unit grid deliberately packs many small objects into each group. The full path prepared 102,400 instances and four batches. The grouped path prepared 150 instances and one batch. Both allocated zero bytes per steady frame. This synthetic case measures submission work. Visual accuracy and GPU cost depend on the actual replacement art, spacing and camera path.

Reproduce from the render module with the same workspace dependencies.

```sh
CGO_ENABLED=0 go test -run '^$' -bench '^(BenchmarkGroupLookup|BenchmarkPropFrame|BenchmarkStaticPropFrame|BenchmarkBuildStaticProps)$' -count=3 -benchtime=250ms -cpu=1 .
CGO_ENABLED=0 go test -run '^$' -bench '^(BenchmarkAutomaticPropFrame|BenchmarkPropFrame)$' -benchmem -count=3 -benchtime=300ms -cpu=1 .
CGO_ENABLED=0 go test -run '^$' -bench '^BenchmarkCellDetail$' -benchmem -count=3 -benchtime=300ms -cpu=1 .
CGO_ENABLED=0 go test -run '^$' -bench '^BenchmarkRenderFrameMixed$/./instances=10000$' -count=3 -benchtime=250ms -cpu=1 .
CGO_ENABLED=0 GOD3_GFX_BACKEND=vulkan go test -count=1 -run '^TestPropVisibilityImage$' .
```

Use a target GPU to measure actual frame time. Check moving cameras, shadowed interiors, the busiest outdoor view and transitions between areas. Compare the slowest frames as well as the average. The image test compares rendered pixels against the same packet with early rejection disabled.

## Reusing shadow maps

The renderer reuses a sun cascade, spot map or point-light face when its
projection, reach and caster poses match the layer already in the atlas.
Light color and brightness can change independently. Camera movement can
invalidate sun cascades while local maps stay valid. Each view checks the
last writer of the shared layer. A room capture borrows the first cascade.

The renderer tests each changed caster's previous and current world-space
boxes against cached projections. The old box removes shadows where the
object used to be. The new box updates shadows at its destination. Groups
of 64 changes share a broad bounds test. Larger crowds use additional
groups. A change to the depth batch layout, a missing transform snapshot
or a failed submission can still require a full refresh.

Skinned and morphed casters keep their previous world boxes. The renderer
includes morph displacement before applying the joint transforms. All
characters sharing a palette see a joint edit, even across separate
batches. Morph records are compared before combining GPU uploads, so an
unchanged record between two edits can keep its shadows. After the last
cached projection becomes dirty, remaining changed poses use conservative
bounds for the next frame. This can cause extra redraws. If nearly every
caster moves and every map changes, tracking can increase CPU time.

Casters with wind deformation, alpha testing or dynamically updated vertex
buffers require fresh maps every frame. Reloading a shadow program also
disables reuse because a replacement can read arbitrary frame fields.

Use `Renderer.ShadowCacheStats()` to inspect `Rendered` and `Reused` for
the last frame. Set `Config.NoShadowCache` to force fresh maps for comparison.
Run `go test -run '^$' -bench '^BenchmarkShadowCachePoses$' -benchmem .`
to measure CPU preparation for 4,096 skinned and morphed casters with
and without pose edits on the null device. Run
`go test -run '^$' -bench '^BenchmarkShadowCacheCrowd$' -cpu=1 -benchmem .`
to compare rigid motion, palette edits and morphs under four spotlights.
The benchmark counts redraws and CPU time. Measure raster cost separately
on the target GPU.

## Particle visibility and lighting

The renderer rejects offscreen billboards before sorting them in each
view. It packs the visible runs together and skips writes for unchanged
instance records. `Config.NoInstanceCulling` disables this early rejection.
Instance storage still reserves enough space for every view to see every
particle.

The light grid retains each selected light's intersecting clusters. It
reuses light masks when only the light color, intensity or
shadow slot changes and the effective range stays constant.

Set `Config.LocalLights` to choose how many point and spot lights each
camera or reflection capture can select. Zero uses 256. The renderer
accepts budgets from 1 to 1,024. The CPU selects the brightest lights
in range. Every cluster can hold every selected light. `Stats().Lights.Overflow`
counts lights beyond the camera budget. By default, 12 full-size
shadow maps are available to local lights (four on Low). A spot takes one
map, a wide spot takes five and a point light takes six.

Enable `Config.VirtualShadows` for scenes with many shadowed local lights.
Each layer holds four half-width pages, giving 48 pages per view or 16 on
Low with the same depth storage. Sun cascades keep their full resolution.
A 9 KiB uniform table per view maps up to 96 logical faces to the atlas.
A spot reserves one face or five consecutive faces for a wide cone.
A point light reserves six consecutive faces.

The renderer reserves one page per face with visible receivers, in light
priority order. If a light cannot fit, it still illuminates the scene
without casting shadows. Spare pages provide finer detail in visible
quadrants. Deforming receivers, lit particles and scenes exceeding 512
visible receiver bounds conservatively request all quadrants.
`VirtualShadowStats()` counts pages, fine and coarse faces, skipped faces
and lights that overflowed. `ShadowCacheStats()` counts each local page
separately. When a layer has reusable pages the renderer clears only
the changed rectangles. If the clear pipeline is unavailable, the renderer
redraws that layer's active pages together.
Each page costs a pass and uses fragment clipping, so check GPU time on
moving scenes. Custom shadow shaders must honor the tile in `ShadowPass`
when paging is enabled.

Set `Config.GPUClusters` to bin lights on Vulkan, DX12 and Metal devices
with sufficient compute and storage capacity. This applies to perspective views with at least 64 local lights in the packet. It defaults
to off. Small packets, probe captures, unsupported devices and failed
optional allocations use CPU binning. `Renderer.GPUClusterStats()` reports
how many views dispatched compute or reused existing GPU lists last frame.

| Local light budget | Masks per view | Light records per view | Extra compute buffers per enabled view |
| --- | --- | --- | --- |
| 256 | 108 KiB | 16 KiB | 182 KiB |
| 512 | 216 KiB | 32 KiB | 202 KiB |
| 1,024 | 432 KiB | 64 KiB | 242 KiB |

Each view also uses 27 KiB for cell headers. For custom budgets the number
of 32-bit words per cell rounds up to a power of two. Measure clustering
and submission on a moving camera with no mesh draws using
`GOD3_GFX_BACKEND=vulkan go test -run '^$' -bench '^BenchmarkVulkanLightBudget$' -benchtime=300x .`.
Scenes with many overlapping lights can spend more time shading each pixel.

To measure CPU preparation on the null device, run the following command
in the render module.

```sh
go test -run '^$' -bench 'Benchmark(ShadowCache|ParticleVisibility|ClusterBinning|ClusterMovingView)$' -benchmem .
```

## Reusing a scene across frames

Use a persistent scene when the game knows which objects changed. The renderer builds a reverse map from object indices to sorted GPU slots. A sparse transform or color change updates only the affected records and visibility bounds.

```go
scene := render.NewScene(packet)
if _, err := renderer.RenderScene(scene); err != nil {
    return err
}
part := scene.Instance(17)
part.Transform[12] += 1
scene.SetInstance(17, part)
scene.UpdateFrame(packet) // cameras, sun, fog, environment and clock
drawn, err := renderer.RenderScene(scene)
```

`Scene.Add`, `Scene.Insert` and `Scene.Remove` change object membership. Removing a record shifts later indices. Use `Scene.RemoveSwap(i)` to move the last object to index `i` when order is unimportant. The return value is its old index. Appending or shortening a compatible final rigid opaque batch can resize only the affected GPU workgroups while the existing buffers have capacity. Use `Scene.Replace` to reconcile all packet arrays, including lights and poses. The scene owns the arrays. The caller still owns meshes, materials, textures and irradiance. Use the scene on the render thread. `Renderer.SceneStats()` separates fresh preparation from sparse edits.

Insertions, removals, mesh replacements and material changes preserve unchanged bounds and draw order. The renderer sorts changed members and merges them with retained runs. It updates moved slots and picking IDs. Temporal AA advances motion history for tagged objects. Dense edits can reuse unaffected runs. `SetBillboard` and `SetParticleLook` update particles independently of mesh preparation. A camera change can repack the visible particles. Changing levels of detail, replacing buffers or missing revisions can still require fresh packing. A failed partial write invalidates the affected mirror.

Use `SetLight`, `SetDecal`, `SetMorph`, `SetJoint` and `SetProbe` to edit individual records. Lights, cluster masks and decals upload changed buffer ranges. A probe box edit rechecks chunks overlapping its old or new bounds. Joint indices refer to `FramePacket.Joints`. A joint edit updates all users of overlapping palettes, including meshes with active morphs. A changed active morph count or unusually dense palette overlap can require fresh preparation.

### Automatic updates and presentation

Enable `render.Config.RedrawOnChange` on the renderer plugin and `window.Config.RedrawOnChange` on the window. The plugin reconciles each new publication with its previous scene and ignores identical simulation ticks. When `scenerender.extract` runs immediately before `render.publish`, it tracks changed indices during extraction. Other producers can call `Renderer.TrackInstanceChanges(packets, indices)` after the last writer finishes the back packet and before publication. Pass every changed existing index, including shifted records. A camera-only update can pass nil. Omit the call when changes are unknown. Invalid indices or a missed publication restore the full comparison. `Renderer.ReconciledInstances()` counts records checked during reconciliation. A stable scenerender world can reuse its extracted ranges without traversing entities. With a store implementing `world.TransformChanges`, propagation records changed global poses and the extractor patches the corresponding submeshes. Other writes, missed history and structural changes trigger full extraction. When this plugin publishes last, it merges two generations of changed indices and writes each changed record once into the returning packet buffer. Structural edits preserve matching records and unchanged view ranges can stay in place. A missed publication, replacement storage or a shifted morph base can require a full copy. Use `scenerender.Plugin.CopiedInstances()` to count copied records. Access `scenerender.Plugin.ReusedExtractions()` to count those hits. Interpolation, streaming and pending uploads wake extraction.

A settled window keeps pumping updates without acquiring another image. OS redraws, camera changes, animation and pending work request new frames. A host may also set `window.Config.NeedsDraw` to wake the window for UI updates. Each requested surface draw paints a fresh image. Custom passes can implement `ViewRevision() uint64` to wake the renderer automatically. Texture owners can register a revision source with `Renderer.WatchViewInput` and call the returned function to unregister it. Increment the revision whenever external content changes. For untracked changes call `InvalidateViewCache`. Offscreen images remain available through `ReadView` while idle.

Direct packet callers can use `Renderer.RenderIfChanged(packet, sceneRevision)`. Increment the nonzero revision for any changed array other than views, including interpolated poses. The renderer checks views, sun, fog, environment and packet revision separately. Zero or `Render` always draws. Surface requests always draw too. Probe refresh, pipelines, GI, exposure and temporal sampling can keep the renderer busy until the image settles.

### Camera visibility and detail

Enable `Config.AdaptiveInstances` for automatic culling on large scenes with Vulkan, DirectX 12 or Metal. With at least 1,024 candidates, 29 or more visible samples out of 32 favor a direct draw unless GPU transparency sorting is active. `Config.GPUInstances` forces supported GPU paths, including compaction for batches of 256 or more. The renderer can reuse visibility for matching view-projection matrices and unchanged inputs. Allow about 117 additional GPU bytes per allocated instance slot for camera compaction, separate from shadow storage.

GPU culling supports opaque and masked materials, wind bounds, temporal AA, dynamic geometry, decals and custom shaders declared rigid. A single compatible translucent batch of at least 256 instances can sort on the GPU. All three desktop backends sort tiles of up to 1,024 records and merge them in the existing instance buffer for larger batches. The sort requires 16 KiB of workgroup storage. Billboards on nonzero layers can draw above or below the sorted mesh. `GPUInstanceStats()` counts candidates, dispatches and reuse without reading back survivor counts.

On these devices, a mixed translucent stream of 256 or more candidates can use a camera-independent sequence of material bindings. The CPU builds this sequence from batch sizes and packs visible billboards per eye. The GPU culls mesh spheres, computes depth, sorts by layer, depth and packet order, then writes occupied runs and indirect draw counts. Moving the camera in a retained mesh-only scene reuses the bounds and bindings without a CPU visibility scan or depth partition. A lighting-only change reuses the sorted output too. With stable membership, sparse mesh edits update individual 16-byte spheres and rerun the GPU sort without reconstructing the binding sequence.

When the device supports indirect first instance, a draw can cover a run of instances. Otherwise the renderer binds the vertex buffer at each sorted slot and sets first instance to zero. In this case a fixed sequence can cover two material groups. The GPU selects one command per visible slot and leaves the other counts at zero.

Both automatic mode and `GPUInstances` budget at most two indirect commands per candidate. If a fixed sequence exceeds this budget, the CPU filters the visible records and partitions their sort keys into cheaper ranges. Sorting and command emission still run on the GPU without readback. Each view uses about 124 GPU bytes per allocated instance, 20 per command and 32 per material group or range. The buffers grow independently. Device storage and dispatch limits, unsupported features and allocation failures select CPU ordering.

Devices supporting multi-draw and indirect first instance can select the level of detail for opaque and masked geometry across up to eight views. Skinning and morph targets contribute joint stretch and morph spread to the projected error. Animated packets use 16 additional bytes per LOD input record. Filtered decal receivers and picking reuse the selected geometry. The GPU writes two 20-byte commands per instance. The first applies camera visibility. Probe captures and shadow passes use the second so objects outside the camera can still reflect and cast shadows. Light-frustum rejection preserves contiguous runs of original slots. Temporal AA uses GPU detail selection for the scene and reconstructs the matching level on the CPU only for tagged motion records. Meshlets retain their own culler. Unsupported configurations and allocation failures fall back to CPU level selection.

Measure CPU work and transfers with `go test -run '^$' -bench '^Benchmark(PropFrame|ResidentCamera|RenderIfChangedIdle|ResidentJoints|SceneOneEdit)$' -cpu=1 -benchmem .`.

## GPU shadow culling

Enable `render.Config.GPUShadowCulling` for scenes where many objects share a mesh and only scattered groups cast into each shadow map. The renderer keeps sorted bounding spheres and workgroup descriptions on the GPU. When batch membership stays stable it uploads only the ranges that changed. For each sun cascade and local shadow map, compute shaders compact the survivors and issue one indirect draw per eligible batch. The same instance data drives masked, skinned and morphed shadows.

Without GPU shadow invalidation, batches below 256 instances use CPU culling. Probe captures and unsupported devices keep the CPU path. The option defaults to off. The extra GPU buffers cost about 117 bytes per slot of instance buffer capacity. Contiguous batches with few gaps can be faster on the CPU. Compare frame times as well as draw counts.

`Renderer.GPUShadowStats()` reports eligible batches, candidate instances and dispatched shadow layers for the latest frame. `RenderStats.CulledCasters` counts CPU rejections only. Reading survivor counts back from the GPU would stall the rendering loop.

Enable `GPUShadowCulling` and `GPUShadowInvalidation` together to select stable sun cascades, fixed local maps and virtual pages on the GPU. Vulkan can include small caster batches alongside large ones. The first camera to use the shared shadow atlas processes changed bounds once. Later cameras reuse matching layers in command order. This requires cached projections and sufficient compute capacity. New projections redraw in full. Unsupported cases and overflow beyond 8,192 moved casters use conservative CPU invalidation. `GPUShadowStats.ConditionalPages` includes all conditional projections. These are excluded from the CPU redraw and reuse totals.

## Sampled and procedural animation

`NewPoseClip` copies uniformly sampled skinning matrices in frame-major order, including inverse bind transforms. Each track selects its start frame and signed speed. The shader interpolates matrices, so bake enough samples to preserve nonlinear motion.

```go
clip, err := render.NewPoseClip(64, samples)
if err != nil {
    return err
}
palette, _ := packet.AddPalette(64)
packet.Instances[0].Palette = palette
err = renderer.SetPosePlayback(clip, []render.PoseTrack{{FramesPerTick: 0.5}})
```

For periodic motion, `NewProceduralPose` stores a rest matrix and a set of parameters per joint. Each joint rotates independently around a model-space pivot and then translates. A sine wave controls both movements. Set `Phase` in cycles and `Angle` in radians. For example, a one-joint mesh can sway around its base every 60 ticks.

```go
clip, err := render.NewProceduralPose(60, []render.PoseOscillator{{
    Rest: mgl32.Ident4(),
    Axis: mgl32.Vec3{0, 0, 1},
    Angle: 0.2,
}})
if err != nil {
    return err
}
palette, _ := packet.AddPalette(1)
packet.Instances[0].Palette = palette
err = renderer.SetPosePlayback(clip, []render.PoseTrack{{FramesPerTick: 1}})
```

Use `NewPoseProgram` for a joint hierarchy with per-actor inputs. List parents before their children. A zero `Parent` denotes a root and `Parent: 1` refers to the first joint. Supply local rest transforms and model-to-joint inverse binds. Layers run in order on each local transform, then the renderer composes the parent chain and applies inverse bind. This example blends a sampled root stride with an independently controlled shoulder rotation.

```go
clip, err := render.NewPoseProgram(60, []render.PoseJoint{
    {
        Rest: mgl32.Ident4(), InverseBind: mgl32.Ident4(),
        Layers: []render.PoseLayer{{
            Samples: []mgl32.Mat4{mgl32.Ident4(), mgl32.Translate3D(0, .05, 0)},
            Cycles: 1, Factors: render.PoseControls{0: 1},
        }},
    },
    {
        Parent: 1, Rest: mgl32.Translate3D(0, 1, 0),
        InverseBind: mgl32.Translate3D(0, -1, 0),
        Layers: []render.PoseLayer{{
            Axis: mgl32.Vec3{0, 0, 1}, Pivot: mgl32.Vec3{0, 1, 0},
            Angle: .6, Factors: render.PoseControls{1: 1},
        }},
    },
})
if err != nil {
    return err
}
palette, _ := packet.AddPalette(2)
packet.Instances[0].Palette = palette
if err := renderer.SetPosePlayback(clip, []render.PoseTrack{{FramesPerTick: 1}}); err != nil {
    return err
}
err = renderer.SetPoseControls(0, render.PoseControls{.8, -.25})
```

The eight channels accept values from −1 to 1. Layer weight equals `Weight` plus the dot product of `Factors` and these channels. Sampled layers clamp the result to [0,1] and blend local matrices. Transform layers clamp to [−1,1] and scale rotation and translation together. A nonzero `Cycles` repeats the samples or modulates a transform by a sine wave. A held track still responds to `SetPoseControls`. Actor indices start at zero. Editing one actor preserves the shared GPU program and temporal history, and normally transfers 32 control bytes plus the 16-byte header.

Use one track per contiguous, matching palette. The renderer samples the shared clip at packet tick plus alpha. Vulkan, DirectX 12 and Metal can write directly into the joint buffer for raster and shadow passes. The control header is 16 bytes per update, with per-track data refreshed every 256 ticks. Temporal reconstruction records current and previous joints in GPU storage. Native Vulkan ray deformation consumes the same joint buffer before the acceleration structure update. Portable traversal keeps raster playback on the GPU and mirrors only changed, referenced palettes for CPU triangles. `GPUAnimationStats().RayJoints` counts the mirrored matrices. Unsupported devices use CPU sampling. `GPUAnimationStats()` reports the selected path and transfer sizes. Pass `nil, nil` to `SetPosePlayback` to restore packet joints.

Automatic GI on all three desktop backends can keep skinned triangle inputs resident. It applies joint transforms before updating the probe acceleration structure. With temporal reconstruction active, GI evaluates a separate palette to preserve the previous frame for motion vectors. Other modes share the raster palette. `GPUAnimationStats().GITriangles` counts GPU-deformed probe triangles and `GIPoseDispatches` counts separate GPU palette evaluations. When the GPU tree builder or its storage requirements exceed device limits, GI samples only referenced palettes on the CPU. The compute pass also accepts packet morphs, combined morphs and skins, built-in wind and live vertex streams. See [deformation inputs](dynamicgi/README.md).

## Animation uploads

Ordinary frame packets from gameplay and Studio play mode can also use GPU animation on Vulkan, DirectX 12 and Metal without installing a baked clip. The renderer looks for dense changes across at least 64 contiguous, equally sized palettes with four or more joints each and at least 2,048 joints total. It verifies matching palettes byte for byte and stores up to 256 distinct poses or one quarter of the actor count, whichever is smaller. The GPU expands these poses from one control record per actor. Unique or sparsely edited poses retain range uploads. `GPUAnimationStats().Gathered` reports the gathered palette count and `GIJoints` counts joints mirrored for probes. This path accepts matrices generated by gameplay code.

Portable ray traversal updates changed leaves and their ancestors in the top-level tree. Retained scenes track filtered instances, shared skin and morph poses, wind and live ocean geometry. `Renderer.RayInstancesVisited()` counts the records inspected. Membership changes and excessive tree cost can require a rebuild. Portable deformation runs on the CPU. See [animated rays](docs/animated-rays.md) for storage limits and the native compute path.

Joint palettes, previous deformation records and per-view virtual shadow tables retain their last successful uploads. An unchanged palette transfers no bytes. Editing a single joint transfers one 64-byte matrix. Fragmented updates merge into at most eight writes per buffer.

Each active morph weight takes 16 bytes in the GPU buffer. Position-only targets use two words per affected vertex. When they move every vertex, the shader reads the deltas directly. Sparse targets use a mask and an offset for each block of 32 vertices. Normals and tangents use the same signed 16-bit precision as positions.

Keep mesh order and weight ranges stable across frames to take advantage of partial uploads. For each of the weight, caster bounds and caster job buffers, the renderer combines nearby changes and issues at most eight writes per frame. It skips unchanged data and retries a full update after a failed write.

Run `go test -run '^$' -bench '^BenchmarkAnimationUploads$' -benchmem .` to measure CPU frame preparation for 8,192 instances on the null device. The `upload-B/frame` metric covers only those three buffers. GPU rendering and display time are excluded.

## Checking Vulkan adapters

Run `tools/check-vulkan.sh /usr/share/vulkan/icd.d/radeon_icd.x86_64.json 'AMD|Radeon'` on Linux with an AMD GPU. Supply a different ICD file and adapter name pattern for another driver. The script checks the adapter actually opened by the renderer, then exercises the camera, motion, transparency, ray, GI and room tests. Review skips for optional hardware ray queries. A software run cannot establish hardware support.
