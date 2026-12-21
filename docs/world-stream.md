# Streaming rigid scenery

Create a `WorldStream` on the render thread. Its `CellSource` maps each integer XZ cell and layer to instances in local metres. Return ready=false while loading and release any owned handles when the stream calls Release. Empty ready cells are cached. Use Invalidate after editing a source. Close the stream before closing the renderer.

1. Pass player and camera positions and velocities in absolute metres to Update. The radius is in cells. Set the 64-bit layer mask to the layers that are visible. Current neighbourhoods win over future positions. The configured capacity bounds the window and Polls bounds acquisition calls per update. The source controls the cost of each call.
2. Set cameras and lights relative to a nearby double-precision origin. Append with the same origin. The stream updates each lens origin and translates cell offsets after double-precision subtraction.
3. Provide a unit cube from −1 to +1 as Proxy to generate bounding boxes for nearby parts that share a material and tint. GroupSize sets the grid width. Near and Far set the complementary fade range. Masks, blended surfaces and wind retain original meshes. Probes and ray views keep full geometry.
4. The optional collision callback receives every resident full-detail instance even when its visual representation changes. The game owns physics registration. Match by cell and entity, and remove colliders on Release.

The GPU regression uses synthetic room, building and tree geometry. It checks precision at an X origin of 2³⁴ metres. It does not measure production asset loading latency.
