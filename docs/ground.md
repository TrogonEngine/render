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

## Tracks in snow, sand and mud

A square of ground around the camera keeps what feet, wheels and bodies press into it. A material with a `TrailSurface` shows it: the surface sinks and its rims rise, with real shadows, and the pressed layer has a colour, roughness and wetness of its own.

```go
snow := &gfx.SurfaceGraph{Trail: &gfx.TrailSurface{Depth: .22, Relief: true, Tint: mgl32.Vec3{.86, .92, 1}, Roughness: .8}}

var tracks render.TrailRecorder // one for the scene
tracks.Move(&render.TrailSource{ID: 1, Shape: gfx.TrailFoot, At: sole, Heading: yaw, Half: mgl32.Vec2{.06, .15}, Depth: .1, Rim: .02}, seconds)

packet.Trails = gfx.TrailField{Size: 25, Center: eye, Seconds: seconds, Fill: .001 / 60} // a millimetre of snow a minute
tracks.Fill(packet)
```

The recorder prints a foot where it comes to rest, and draws an unbroken line under everything else, at any frame rate. `At` is a point on the ground as it is without tracks, since the renderer does not know your terrain. A game can fill `packet.TrailStamps` itself too. Stamps are numbered and used once, so a packet that is not drawn loses nothing.

`Wall` says how steep the sides stand: 0.7 in dry sand, 1.5 in mud and 3 in snow. `Fill` levels a track with falling snow, and `Level` lets the wind take a share of it each second. The nodes `track` and `track_height` let a surface graph do more with a track, for example show the soil at its bottom.

`Relief` uses the [displacement](materials.md#displacement) of the renderer, so it follows its limits: Vulkan, DX12 and Metal, a mesh without skin or targets, and at most 262,144 triangles. Give a large ground a grid of cells of a metre or less, as an edge gets 64 segments at most. The displaced mesh only replaces the original while tracks are near. Without `Relief` the tracks change the light and the material only. Rays see the ground `Depth` lower than it is, so that the floor of a track does not lie under it. Other backends show no tracks.

The map has `Config.TrailGrid` cells a side, 1024 by default, with 8 bytes each. It is made when a packet first has a field. A field of 25 m has cells of 2.4 cm, which show a shoe but not its pattern. Tracks that leave the square are gone. A track is on one level: it does not show on a floor more than a metre above or below.

In a scene, `gfx.tracks` makes the field around the camera, and `gfx.track_source` marks what presses. Put it on an entity at the sole of each foot or under each wheel.

Two walkers, a ball and two wheels, with three materials that fill the picture, take 1.8 ms more on an RTX 3070 Ti at 1920x1080. The shading is 0.25 ms of that. The rest are half a million triangles of relief.

## Grass that bends away

Plants part around legs, wheels and rolling stones, swing back when they are free, and stay low for a while where somebody walked. This comes on top of the [wind](../ATMOSPHERE.md).

```go
grass := gfx.MaterialDesc{Wind: gfx.WindBend{Bend: .2, Flutter: .02, Push: 4}, DoubleSided: true}

packet.Grass = gfx.GrassField{Size: 32, Center: eye, Seconds: seconds, Recovery: 6}
packet.Grass.Pushers = append(packet.Grass.Pushers, gfx.GrassPusher{ID: 1, At: shin, Radius: .12})
```

`WindBend.Push` says how many radians a metre of the plant leans when it is pressed flat. The mesh must stand on its own origin, with Y upwards. A blade bends into an arc and keeps its length, and its normals turn with it. Shadows and motion vectors follow.

Each cell of a square around the camera has a spring. `Swing`, `Damping` and `Recovery` set how it comes back. The renderer solves only the cells that somebody touched, on the processor, and exactly for the time that passed. So it works on every backend and at any frame rate, and costs nothing once all plants stand. The map has `Config.GrassGrid` cells a side, 256 by default: 12.5 cm each for a field of 32 m. All vertices read the same map, so the number of blades does not matter to it.

In a scene, a material file has `"wind": {"bend": 0.2, "flutter": 0.02, "push": 4}`, `gfx.grass` makes the field around the camera, and `gfx.grass_pusher` goes on shins, wheels and stones.

A pusher works on everything above and below it: leave out those that are high in the air. Ray tracing sees the plants upright.

115,000 blades with a walker and a ball take 0.1 ms more of the GPU and 0.4 ms more of the CPU on an RTX 3070 Ti at 1920x1080.

## Hair that shades itself

A shadow map knows only the first strand: behind it all hair is equally dark. With a hair volume, light fades with the hair it has to pass. Thick hair is dark inside, thin places and the edge let light through, and that light takes on the colour of the strands.

```go
hair := groom.Material // of characters/appearance, or any material with Optics.Strand
hair.Params.Optics.StrandShadow = 1

packet.HairVolumes = append(packet.HairVolumes, gfx.HairVolume{Center: head, Rotation: turn, Radius: .25})
```

`HairVolume` is a cube that must hold the head with all its hair. Let it move and turn with the head bone. `StrandShadow` 1 counts the strands as they are drawn. If one tube stands for ten hairs, 10 is right. Cards with a texture need about the share of them that is hair, times two. In a scene, the material file has `"optics": {"strand": true, "strand_shadow": 1}` and `gfx.hair_volume` goes on the head bone.

Compute passes count the triangles of the hair in 64 cells a side (`Config.HairGrid`), with their skin and morph targets, and follow the light of the sun, the moon and the surroundings through them. Lamps are followed in the lit pass, with fewer steps. Solid meshes in the cube shade the hair too. The cells are counted again only when something in the cube or the light moves. For that the shadow map is asked at the side of the cube, so a hat or a wall outside still shades the hair.

This needs Vulkan, DX12 or Metal, and opaque or masked strands with the built-in surface. The four volumes nearest to the camera count, and the rest draws as before. Meshes that are more than 16 times as large as the cube, and surfaces with relief, do not shade the hair in it. The volumes take 11 MB, from the first one on.

Two heads with 1.3 million triangles of hair each take 1.5 ms on an RTX 3070 Ti at 1920x1080: 1.3 ms to count and 0.2 ms to shade. Heads that hold still cost only the latter.
