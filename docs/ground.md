# Crowds, cloth, tracks and grass

These features cost nothing until a packet or a scene asks for them. Draw them all with `go run ./cmd/ground -out captures`, and measure them with `-time`.

## Baked motion for crowds

A skinned figure needs its joints computed and uploaded in every frame. A crowd can keep its motion in the mesh instead. `gfx.BakeSkin` turns clips of a skinned mesh, and `gfx.BakeVertices` any motion of vertices, into a mesh with a `gfx.BakedMotion`:

```go
mesh, err := gfx.BakeSkin(figure, []gfx.SkinClip{{Name: "walk", Rate: 30, Loop: true, Joints: 24, Matrices: walk}, idle})
id, err := renderer.CreateMesh(mesh)

packet.PlaySeconds = seconds // of the simulation
instance.Play = packet.AddPlay(gfx.ClipPlay{Clip: 0, Start: phase, Speed: 1.1, Next: 1, NextSpeed: 1, Blend: .3})
```

The vertex shader reads the two nearest steps of a clip and mixes them, for one or two clips. A play stays the same while it goes on, and thousands of instances can share one. LODs, shadows, probes, picking and motion vectors follow the shape: give the instance a `MotionID` as for a skin. The step rate can be low, because the steps are mixed.

A vertex takes 12 bytes a step: 16 bits for each axis of the position within the clip's box, and a packed normal and tangent. A figure of 5,000 vertices with 60 steps is 3.6 MB. The data is in a storage buffer, not in a texture. A texture would limit the size to 8192 texels a side, and the exact steps need no filtering.

A mesh has a baked motion or a skin or morph targets, not two of them. Attach a hat or a weapon to a figure by baking it into the mesh. Two clips that differ a lot shrink the limbs while they are mixed, since the positions are mixed and not the joints, so keep such changes short. Ray tracing builds the triangles of each play anew, as for a mesh with morph targets, so keep large crowds out of it.

The asset importer makes such meshes from [Alembic files](https://github.com/TrogonEngine/assets/blob/main/GUIDE.md#alembic-caches). `go run ./cmd/ground -cache flag.mesh -scene cache` draws a baked one.

In a scene, `gfx.clip_play` beside a `gfx.mesh_instance` plays clips by name.

On an RTX 3070 Ti at 1920x1080, 5,400 walking figures of 10,000 triangles with two LODs take 7.8 ms a frame, and 10.1 ms with `SetPosePlayback`. The CPU needs 7.8 ms instead of 10.9 ms. 14,400 figures take 14.3 ms. A skin cannot draw as many: a frame has room for 65,536 joints.
