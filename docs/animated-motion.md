# Animated motion vectors

Enable `render.AATemporal` or `render.AATemporal4x` and give each moving
opaque or alpha-masked part a stable, unique `gfx.Instance.MotionID`.
Submit the current transform, palette and morph range as usual. The renderer
retains its own copy of the last submitted pose. Packet order and palette
offsets can change every frame.

Scene morphs and posed character parts use `TrackEntityMotion` to
derive the ID from the entity UUID and submesh, including rest frames.
Explicit IDs take precedence. Use IDs below 2⁶³ for manually tracked parts
to keep the two namespaces separate.

For a character with several submeshes, keep a separate ID for each visible
part. The parts can share a joint palette. To teleport an object, give its
parts fresh IDs. Set `view.Lens.Cut` for one frame when switching cameras.

The velocity pass applies each frame's morph weights before skinning. It
also handles a return to the base shape when the new weight count is zero.
Changing mesh, submesh or level of detail invalidates that part's previous
position. An incomplete or failed render discards pose history.

Set `view.Lens.MotionBlur` above zero to use these velocities for shutter
blur, including when the camera is stationary. The lens and temporal
resolve share one scene-resolution RGBA16F texture. The shutter uses the
existing sample and pixel limits. With temporal AA disabled, the lens uses
camera motion alone.

Untagged parts and blended surfaces contribute no object vectors. The pass
does not retain previous procedural wind, particle or custom vertex shader
state. The first tracked skin or morph in a frame also requires storage
for the previous and current joint or active-weight streams.
