# Dynamic diffuse lighting

The room demo derives its lighting geometry from the submitted meshes.
By default, Vulkan runs three diffuse bounces on the GPU. Other backends
run the same paths on the CPU. From the render module, run

```sh
go run ./dynamicgi/cmd/room -out /tmp/room
go run ./dynamicgi/cmd/room -report -out /tmp/room
go run ./dynamicgi/cmd/room -gi cpu -bounces 2 -out /tmp/room-cpu
GOD3_GFX_BACKEND=vulkan go test ./dynamicgi/...
```

Compare the white receiver in left.png, right.png and blocked.png. A white point
light moves from the red wall to the blue wall, then a black partition blocks
the lamp and the blue wall. The default includes direct lighting and shadows.
Use `-direct=false` to isolate bounced light.

Open `lighting.html` from the report directory to compare direct, indirect
and combined captures at nine positions and behind the partition. The same
white lamp stays above and in front of the ball with a fixed range and
exposure. Only its horizontal position changes. The sphere and the top of
the plinth participate in the bounce calculation. The offline report
shows CPU encoding time and, when available, GPU timestamps for each
render pass. The separate probe dispatch runs before frame profiling.
The memory counter covers tracked buffers and textures.

The separate reflection and shadow ray option defaults to off. Use `-rays compute` for portable traversal
or run this command from the render module in the engine workspace on
a Vulkan device with ray queries.

```sh
GOD3_GFX_BACKEND=vulkan go run -tags trogon_rayquery ./dynamicgi/cmd/room -report -rays hardware -out /tmp/room-hardware
```

The demo stops if hardware traversal was requested and the renderer
fell back to compute. Select the diffuse path independently with
`-gi gpu`, `-gi cpu`, or `-gi proxy`. The first two support `-bounces 1`
through `-bounces 8`. The Vulkan test reads back probe coefficients for
comparison with the CPU and checks the rendered wall colors and partition.
The [ray tracing guide](../docs/animated-rays.md) covers application setup
and fallback behavior.

## Mesh lighting in a game

Keep the immutable data used for uploads, keyed by renderer handles. For
example, given a baked `*assets.Mesh`, a baked `*assets.Material` and your
texture resolver, fill these maps as each asset loads.

```go
src := dynamicgi.Sources{
    Meshes:    make(map[gfx.MeshID]*gfx.MeshData),
    Materials: make(map[gfx.MaterialID]*gfx.MaterialDesc),
}
mesh, err := bakedMesh.MeshData()
if err != nil { return err }
id, err := r.CreateMesh(&mesh)
if err != nil { return err }
src.Meshes[id] = &mesh
mat := bakedMaterial.MaterialDesc(resolveTexture)
mid, err := r.CreateMaterial(&mat)
if err != nil { return err }
src.Materials[mid] = &mat
```

Use those same handles in the packet. Replace entries when the source
assets change and delete them on unload. Create one scene per volume.
Supply optional static SH coefficients in the volume, excluding the
dynamic lamps and emissive surfaces that the tracer will account for.

```go
scene, err := dynamicgi.NewScene(gfx.IrradianceVolume{
    Min: mgl32.Vec3{-3, 0, -3}, Max: mgl32.Vec3{3, 4, 3},
    Res: [3]int{9, 5, 9},
}, 128, 3) // rays per probe and maximum surface hits
if err != nil { return err }
defer scene.Close() // before renderer and device shutdown

// On the render thread, each frame after filling packet
if _, err := r.UpdateSceneGI(&packet, scene, src, 32); err != nil { return err }
if err := r.Render(&packet); err != nil { return err }
```

`UpdateSceneGI` sets `packet.Environment.Irradiance` and writes the
renderer’s storage buffer directly. One compute workgroup per probe
traces the paths and reduces the results into the four coefficients
for each channel. The caller gets the remaining probe count. Moving
objects and lights invalidate the grid without restarting its cursor.
The first update initializes unvisited probes to their baked values.
Static, converged scenes skip dispatch. `scene.Volume()` describes the
grid and its initial CPU coefficients while GPU updates are active.
Keep the same scene bound until drawing. Rendering another volume
replaces the shared storage and the next update starts a new sweep.

For CPU rendering or a readable snapshot, use the following in place
of the GPU update. Call `scene.Close()` first when leaving GPU mode.

```go
if _, err := scene.Update(&packet, src, 32); err != nil { return err }
packet.Environment.Irradiance = scene.Volume()
```

Include off-camera blockers in the packet. The CPU builds a stackless
BVH from full-resolution indexed submeshes, applying morphs, skinning
and model transforms. Lighting changes reuse the BVH. With stable packet
order, moving or deforming a mesh updates its triangles and refits only
the affected branches. Shared palettes and morph weights update every
instance that uses them. Material edits with unchanged geometry leave
bounds alone. Changes to the instance count or the number of contributing
triangles per instance rebuild the tree. Large movements also trigger a
rebuild when the sum of node surface areas exceeds twice its value at the last build. At equal distances,
rays prefer the first triangle in packet order.

The GPU keeps its sampling directions and baked coefficients resident.
Adjacent edits share an upload. Highly fragmented updates coalesce into
at most 64 writes per geometry buffer. Changed lighting or geometry still
refreshes the full grid over the configured probe budget.

Run `go test -run '^$' -bench BenchmarkScenePrepare -benchmem ./dynamicgi`
to measure CPU scene preparation for 1,024 cubes with one moving object,
one changing pose or no motion. This excludes tracing and GPU uploads.

Two-sided triangles use instance tint, constant linear base color, metallic and
emission. The tracer skips blended geometry and applies the alpha
cutoff to constant opacity. Texture sampling, wind and specular
transport are outside this diffuse model. Each hit checks visibility
toward the sun, point and spot lights, then continues along a
deterministic cosine-weighted direction until the path ends.

## Single-bounce proxies

Use `-gi proxy` to exercise the smaller CPU model. Create a grid once,
optionally supplying baked SH for static light sources.
Update it with the complete current proxy and lamp lists before rendering.

```go
grid, err := dynamicgi.New(gfx.IrradianceVolume{
    Min: mgl32.Vec3{-3, 0, -3}, Max: mgl32.Vec3{3, 4, 3},
    Res: [3]int{9, 5, 9},
}, 128)
if err != nil { return err }

// Each frame
if _, err := grid.Update(walls, packet.Lights, 32); err != nil { return err }
packet.Environment.Irradiance = grid.Volume()
```

Each sheet spans Center ± U ± V in world space. For a sphere provide
Center and a positive Radius with zero U and V. Rays entering the sphere
see its curved surface. Probes inside the sphere can sample the surrounding
room. Supply linear albedo
and optional outgoing emission. The CPU traces a single diffuse bounce and
checks visibility from probe to surface and surface to point or spot light.
Shadow map settings only affect direct lighting. Keep the proxy set small
because every ray scans it linearly. This mode uses only explicit blockers.

Each call above traces at most 32 probes. Moving lights leave the cursor in
place, so the entire grid refreshes in 13 frames. Treat published snapshots as
read-only. Changed frames copy and upload the complete grid. Converged scenes
reuse their last snapshot. Diffuse interpolation can leak through thin walls.
The low renderer preset ignores irradiance volumes.

The four spherical harmonic coefficients per channel approximate diffuse
irradiance. The directional term is limited to the average term to keep
each channel nonnegative for every unit normal. This prevents artificial
complementary colours on the side facing away from a strong bounce.
