# Hierarchical mesh streaming

`geometrypages` lets a scene keep a continuous coarse surface while transferring only the patches detailed enough for the current cameras. It runs on the renderer thread. The renderer still handles the resulting meshes' draw batching, frustum culling, shadows and optional meshlet culling.

## Automatic partitioning

Call `Partition` once at load time or during baking. Supply a rigid
world-space triangle mesh and one renderer material ID for each input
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
triangles can force every leaf to remain pinned. The minimum budget is
156 bytes, enough for three widened vertices and three indices.

The in-memory example retains every page on the CPU. To bound CPU memory
at runtime, bake `h.Pages` and each mesh returned by `h.Load(i)` into your
own storage, then supply a custom loader as below. Rebind material IDs
after loading assets in a new renderer.

## Preparing a custom hierarchy

Store one world-space mesh per page. Start with a root at index 0. Give every root parent −1. Other pages name an earlier parent index. Its bounding sphere must enclose the entire patch at every detail level. Set `Error` to the maximum deviation in metres from the most detailed surface. A leaf usually has zero error. A group of children must cover the same region as its parent. Match boundary vertices between adjacent patches at every level to avoid cracks.

`Load` receives a page index and supplies one immutable rigid `gfx.MeshData`. A page may contain meshlets. Use one material per page and assign it to `Page.Material`. The loader can read independently stored patches from disk or supply cached meshes. Keep slow I/O off the renderer thread by serving prepared pages and returning a temporary error on a cache miss.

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

`Append` spends its byte budget on staged writes to vertex and index buffers, rounded down to a multiple of four. On a read or upload error, the packet still includes a complete drawable surface. A later call can retry. Submit each packet before calling `Append` again, since eviction retires old mesh handles.

## Limits and verification

A page's transfer size is 48 bytes per vertex plus four bytes per index. The resident payload bound is `Slots × PageBytes`. It excludes staging, CPU mesh data, auxiliary ray tracing or meshlet buffers, and resources waiting for in-flight draws to finish. Mesh decoding, validation and buffer allocation time are outside the byte budget. Only rigid geometry is supported. Source cracks and UV distortion require asset fixes.

Run `go test ./geometrypages` in the render module. The automatic partitioning tests verify original triangle coverage, matched borders, UV and tangent preservation, and rendered material coverage at mixed detail levels. The rendered sibling-swap test checks readback before and after the second half of a surface arrives. Use `GOD3_GFX_BACKEND=vulkan go test ./geometrypages -count=1` to run it with Vulkan.
