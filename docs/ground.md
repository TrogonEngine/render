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

## Cloth

`NewCloth` turns a mesh into a sheet that hangs, drapes and flies. Position-based dynamics solve it with compute passes on Vulkan, DX12 and Metal, and on the processor elsewhere.

```go
flag, err := renderer.NewCloth(render.ClothDesc{Mesh: sheet, Pins: hoist, Weight: .11, SelfCollision: true})

err = flag.Step(render.ClothFrame{Seconds: seconds, Attachments: []mgl32.Mat4{pole}, Wind: wind, Gust: .4,
	Colliders: []render.ClothCollider{render.ClothCapsule(hip, knee, .09, .2)}})
packet.Instances = append(packet.Instances, gfx.Instance{Mesh: flag.Mesh(), Transform: flag.Transform(), MotionID: 7})
```

Each pin holds a vertex to one of the frame's attachments: a pole, a hand, or the shoulders of a figure, taken from its joints. Colliders are spheres, capsules and boxes with rounded edges, 32 at most. They and the pins move in a straight line between two frames.

The solver takes fixed ticks of 1/120 s with four steps each, whatever the frame rate is, and looks ahead by the rest of a tick when it draws. The threads, their diagonals and the bending each have a stiffness in physical units, and the way to the nearest pin along the sheet is a hard limit. So a fine sheet does not sag like rubber. Threads give way when they are pushed together, because real ones buckle in waves that are smaller than a cell.

Use a grid of even cells. A cell of 2 to 3 cm is enough for clothes. A mesh with a fan around one point is refused. `SelfCollision` keeps the folds apart by three quarters of a cell, so a coarse sheet looks thick where it lies on itself. A fast body can still pass through a sheet if it moves more than its own radius in a step of 2 ms.

Set `DoubleSided` on the material. Shadows, motion vectors and hardware ray tracing follow the sheet. Ray tracing without hardware support, and probes baked on the processor, see a sheet that is solved on the GPU as it was at the start: set `Processor` if that matters. The renderer does not know the exact bounds. A pinned sheet is culled by the longest way from its first pin, and a loose one by `Reach`.

In a scene, `gfx.cloth` beside a `gfx.mesh_instance` makes a sheet of its mesh. A box pins it to its entity, which can be a child of anything that moves. `gfx.cloth_collider` marks the bodies that push it.

A sheet of 65 by 65 points takes about 0.4 ms for a frame of a sixtieth on an RTX 3070 Ti, and 0.7 ms with `SelfCollision`. A sheet that is not stepped stands still and costs nothing.
