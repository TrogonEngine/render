# Hierarchical mesh streaming

`geometrypages` lets a scene keep a continuous coarse surface while transferring only the patches detailed enough for the current cameras. It runs on the renderer thread. The renderer still handles the resulting meshes' draw batching, frustum culling, shadows and optional meshlet culling.

## Automatic partitioning

Call `Partition` once at load time or during baking. Supply a rigid or skinned
triangle mesh with optional sparse morph targets and one renderer material ID for each input
submesh. Supply nil to use the default material throughout.

```go
h, err := geometrypages.Partition(source, 64 << 10, materials)
if err != nil {
    return err
}
stream, err := geometrypages.New(r, h.Config(128, 1.5))
if err != nil {
    return err
}
defer stream.Close()
// Use stream.Append for each fresh frame packet as shown below.
```

The builder partitions each material independently by triangle centroid
along the longest axis. Leaves preserve all source triangles. It groups
nearby siblings and collapses short interior edges until their parent fits
the same byte budget. Surviving vertices keep all source attributes.
The builder protects open borders and duplicated positions and rejects
collapses that reverse triangle winding or UV orientation. It estimates
error conservatively by summing the longest displacement in each
collapse pass along the worst child path. Existing meshlets and LODs
are discarded.

If simplification cannot meet the limit safely, the siblings remain
independent roots. `h.Roots` gives the minimum slot count. Leave extra
slots for refinements. Small page limits and meshes made of disconnected
triangles can force every leaf to remain pinned. The minimum budget for a standard rigid layout is
156 bytes, enough for three widened vertices and three indices.

## Bake once and stream from a file

Call `geometrypages.Bake(writer, source, 64 << 10)` offline. Open the resulting file with a fresh set of material handles, one per source submesh. Keep the file open until the stream closes. Baked pages carry local vertex indices and sparse position, normal and tangent deltas in target order. Rebuild earlier page archives with `Bake`.

```go
archive, err := geometrypages.OpenArchive(file, size, materials)
if err != nil {
    return err
}
cfg := archive.Config(archive.Roots+128, 1.5, 4)
cfg.GPURequests = true
cfg.UploadTime = 2 * time.Millisecond
stream, err := geometrypages.New(r, cfg)
if err != nil {
    return err
}
defer stream.Close()
```

The directory contains error bounds, material ordinals, sizes and checksums. The reader verifies the directory first and each payload on demand. One worker reads up to four outstanding detail pages in this example. A stale read can finish after camera travel. The streamer discards its result if no longer requested. Closing waits for an active read. A zero decode limit uses synchronous reads.

`GPURequests` requires the built-in passes, desktop compute and asynchronous readback on Vulkan, DirectX 12 or Metal. The first frame draws the roots. Compute passes project conservative page bounds against the last submitted depth pyramid across all active views. One pending readback returns four bytes per page. Continue ticking while `FeedbackPending` or `Pending` is nonzero. Stable geometry and camera data stop new requests. The engine enables this path for eligible scene meshes. If the viewport or placement count later exceeds device limits, the stream switches to CPU projection.

Use `AppendInstances(packet, placements, bytes)` to share a hierarchy between
placements. Each placement is a `gfx.Instance` with a model matrix, tint and
optional material override. Provide a unique motion ID per moving copy.
Each copy draws the finest level needed by any view or placement.

For animation, include joint palettes and morph weights in each frame
packet. Set `Instance.Morphs` from `packet.AddMorphs` in source target order.
All pages of a placement share those weights. For `AppendInstances`,
set `Config.MotionRadius` to the largest combined skin and morph
displacement in local metres across the clip. For different bounds on
each copy, use `AppendBoundedInstances(packet, placements, radii, bytes)`.
Pass one finite, nonnegative local radius per placement. These values
override the configured radius for one call. The scene plugin computes
them from the current pose by default. The streamer adds the material's
wind margin in world units. Use orthogonal model axes.

## Preparing a custom hierarchy

Store one object-space mesh per page. Start with a root at index 0. Give every root parent −1. Other pages name an earlier parent index. Its bounding sphere must enclose the entire patch at every detail level. Set `Error` to the maximum deviation in metres from the most detailed surface. A leaf usually has zero error. A group of children must cover the same region as its parent. Match boundary vertices between adjacent patches at every level to avoid cracks.

`Load` receives a page index and supplies one immutable `gfx.MeshData`. A page may contain meshlets. Use one material per page and assign it to `Page.Material`. The loader can read independently stored patches from disk or supply cached meshes. Keep slow I/O off the renderer thread by serving prepared pages and returning a temporary error on a cache miss.

## Rendering

```go
stream, err := geometrypages.New(r, geometrypages.Config{
    Pages: hierarchy, Load: loadMesh,
    Slots: 128, PageBytes: 256 << 10, PixelError: 1.5,
})
if err != nil {
    return err
}
defer stream.Close() // before closing r

// Once per frame, after filling a fresh packet and its perspective views.
stats, loadErr := stream.Append(packet, 512 << 10)
if loadErr != nil {
    log.Printf("geometry streaming: %v (%d pending)", loadErr, stats.Pending)
}
return r.Render(packet)
```

All roots load synchronously during `New`. Each frame ranks possible refinements by the largest projected error across the packet's views. A refinement reserves all children plus their ancestors. A group that would exceed the slot limit stays coarse and increments `Stats.Limited`. Completed but currently unused pages stay cached until space is needed. Moving a camera can cancel an obsolete partial transfer.

`Append` spends its byte budget on staged writes to vertex, index and packed morph buffers, rounded down to a multiple of four. On a read or upload error, the packet still includes a complete drawable surface. A later call can retry. Submit each packet before calling `Append` again, since eviction retires old mesh handles.

## Limits and verification

Each vertex costs 48 bytes or 72 with UV1 and color. Skinning adds 32 bytes. Each index costs four bytes. The partitioner reserves space for each target and the streamer charges the actual packed delta bytes. The resident payload bound is `Slots × PageBytes`. It excludes staging, CPU mesh data, auxiliary ray tracing or meshlet buffers, and resources waiting for in-flight draws to finish. Mesh decoding, validation and buffer allocation time are outside the byte budget. `UploadTime` checks a soft deadline between writes of at most 64 KiB. A driver call may overrun it. `Denied` counts pages held back when a complete sibling group cannot fit in shared GPU headroom. Source cracks and UV distortion require asset fixes.

Run `go test ./geometrypages` in the render module. The automatic partitioning tests verify original triangle coverage, matched borders, UV and tangent preservation, and rendered material coverage at mixed detail levels. The rendered sibling-swap test checks readback before and after the second half of a surface arrives. Use `GOD3_GFX_BACKEND=vulkan go test ./geometrypages -count=1` to run it with Vulkan.
