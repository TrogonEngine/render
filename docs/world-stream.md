# Streaming rigid scenery

Create a `WorldStream` on the render thread. Its `CellSource` maps each integer XZ cell and layer to instances in local metres. Return ready=false while loading and release any owned handles when the stream calls Release. Empty ready cells are cached. Use Invalidate after editing a source. Close the stream before closing the renderer.

1. Pass player and camera positions and velocities in absolute metres to Update. The radius is in cells. Set the 64-bit layer mask to the layers that are visible. Current neighbourhoods win over future positions. The configured capacity bounds the window and Polls bounds acquisition calls per update. The source controls the cost of each call.
2. Set cameras and lights relative to a nearby double-precision origin. Append with the same origin. The stream updates each lens origin and translates cell offsets after double-precision subtraction.
3. Provide a unit cube from −1 to +1 as Proxy to generate bounding boxes for nearby parts that share a material and tint. GroupSize sets the grid width. Near and Far set the complementary fade range. Masks, blended surfaces and wind retain original meshes. Probes and ray views keep full geometry.
4. The optional collision callback receives every resident full-detail instance even when its visual representation changes. The game owns physics registration. Match by cell and entity, and remove colliders on Release.

The GPU regression uses synthetic room, building and tree geometry. It checks precision at an X origin of 2³⁴ metres. It does not measure production asset loading latency.

## Loading CPU data off the render thread

Pass a thread-safe decoder to `NewAsyncCells(workers, decode)` and use the result as the stream source. A full worker pool defers new requests without blocking the frame. Return local instances referencing shared, already uploaded handles. The decoder must honor cancellation. Invalidation cancels the old generation and a replacement request cannot observe its result. Errors reach Update and the next poll retries. Close the stream, then close the source to join outstanding workers before retiring shared assets.

## Working sets and collision lifetimes

Set `Budget` to the space reserved for streamed content after deducting permanent
assets. Give `Estimate(key)` the decoded CPU and uploaded GPU costs from the
world's cell manifest. A zero limit leaves that pool uncapped. The planner
charges pending reads too, admits complete cells in distance order, and
continues past oversized cells. `SetBudget` refreshes estimates and evicts
excess cells at the next `Update`, even with a stationary camera. Without
prediction, motion within a cell reuses the previous plan.

`Reserved` tracks the admitted estimates. The actual device can retain retired
buffers until earlier frames finish. `Pending` counts admitted cells awaiting
data. `Denied` counts requests beyond capacity or budget. A settled stream
can have denied cells. A requested GPU capture also includes the
`World streaming` stage and its residency counters.

Implement `CellCollisions` on a physics adapter and assign it to
`WorldStreamConfig.Collisions`. `LoadCell` receives the absolute origin
and full-detail, cell-local instances once when a populated cell is ready.
Copy any data needed after the callback. `UnloadCell` runs before source
release on movement, invalidation, shutdown and a failed partial load.
Queue operations for the simulation thread if physics advances elsewhere.
The per-frame callback in `Append` remains useful for debug overlays.

## Camera-driven ECS asset requests

For scenes made from mesh components, enable the viewport window when
creating the extraction plugin.

```go
plugin := scenerender.New(scenerender.Config{
    Partition: scenerender.Partition{
        Size: 32, Radius: 4,
        Budget: render.CellBytes{CPU: 256 << 20, GPU: 384 << 20},
        Estimate: func(g assets.GUID, kind assets.Kind) render.CellBytes {
            return manifest[g].Reservation
        },
    },
    GeometryUploadBytes: 1 << 20,
})
```

Build `manifest` with the mesh and material costs, including implicit
dependencies such as textures and default materials. The extractor
charges repeated GUIDs once and accepts complete cells. Omit both
`Estimate` and `Budget` for a distance-only window. Use `Always` for
landmarks and large scenery crossing several cells. Cell assignment
follows the interpolated entity origin. Mesh entities outside the window
make no new asset requests. The existing collector releases unused
uploads and registry handles after the normal grace frame.

The ECS still simulates the world and visits mesh transforms. Lights,
decals, pinned entities and camera-less captures have independent demand.
Keep headroom for those, pending GPU frees and renderer work buffers.
`plugin.PartitionStats()` reports viewport admission and estimated costs.

With geometry streaming enabled, the plugin shares a 1 MiB default
detail-transfer allowance across all meshes per extraction. The 256 KiB
per-submesh limit still applies. Transfer priority rotates while publication
order remains stable. Root pages load synchronously. Unrequested details
retire after 120 extractions of that mesh or immediately on a memory
denial. A live capture protects its mesh pages. Inspect
`plugin.GeometryStats()` for uploaded bytes, pending and denied pages,
residency and evictions.

The plugin partitions large meshes per submesh so each part keeps its
authored material or instance override. Morph weights follow the mesh
asset and entity. To animate a skin, supply both `scenerender.Config.Skin`
(vertex influences by mesh UUID) and `Pose` (current mesh-local joint
matrices by entity UUID). Page-specific motion IDs keep neighboring
patches independent.

With the default `MotionRadius` of zero, the plugin records a rest box
per joint and the maximum position change on each axis per morph target
at mesh upload. Each frame it combines signed morph weights with the
current joint transforms once per placement. Geometry and virtual texture
requests share this conservative bound. A known rest pose can use a
zero bound. If the plugin cannot bound a pose, it requests full coverage
within the transfer budgets.

Set a positive `MotionRadius` to use a fixed bound across clips. Choose
the largest combined skin and morph displacement in local metres over
all supported poses. The renderer adds the material's wind margin after
transforming the bound into world space.

Run `go test -run 'TestWorldStream|TestCellBytes|TestPartitionDemand|TestAggregateGeometry|TestIdleDetail' . ./scenerender ./geometrypages`.
The working-set regression crosses 1,024 cells and checks collision
rollback, budget changes and allocation-free movement within a cell.
