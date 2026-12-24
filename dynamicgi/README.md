# Dynamic diffuse lighting

The room demo derives its lighting geometry from the submitted meshes.
By default, Vulkan, DX12 and Metal run three diffuse bounces on the GPU. Other backends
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
and combined captures at nine positions. Use the partition selector to
compare the open room with a solid barrier at the blue wall. Mesh GI also
offers perforated and translucent sheets. At two or more hits, the two
glass captures enable specular transport and keep coverage and tint fixed.
Compare an index of refraction of 1 (air) with 1.5 (glass).
Select indirect lighting to see
their effect on bounce alone. Direct shadows depend on the selected
shadow path and may treat blended surfaces differently. The same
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
through `-bounces 8`. The native tests read back probe coefficients for
comparison with the CPU and checks the rendered wall colors and partition.
The [ray tracing guide](../docs/animated-rays.md) covers application setup
and fallback behavior.

## Automatic lighting in the renderer

Enable lighting before loading meshes and materials. Include off-camera
blockers in each frame packet. The renderer uses the meshes, textures,
lights and animation poses already supplied by the engine.

```go
cfg.DynamicGI = render.GIConfig{
    Enabled: true, Quality: "medium", Rays: 64, Bounces: 3, ProbeBudget: 32,
    Sweeps: 32,
}
r, err := render.New(dev, cfg)
```

Use the normal `r.Render(packet)` loop. `r.GIProgress()` reports remaining
probe visits and whether automatic updates ran on the last frame.
`r.Settled(revision)` includes those visits in `PendingProbes`. Hold a
scene still while waiting for a converged capture. Automatic GI skips
meshes and materials destroyed after the packet was extracted. With built-in
passes on Vulkan, DX12 or Metal, each changed scene schedules 32 sweeps
by default. Set `Sweeps` from 1 to 32. Fewer settle sooner and submit less
work, but leave patches of light on the walls. The sweeps share one evenly
spread sequence of directions, so each fills the gaps left by those before
it. Rays come in opposite pairs to cancel directional bias in uniform
lighting. Each probe replaces its previous lighting on the
first visit after an edit. Subsequent visits average all samples from
the new scene, including rare hits on small emitters. An unchanged
scene stops submitting work after `Sweeps × probe count` visits. Each
dispatch can visit a given probe at most once. Repeated edits keep the
cursor moving but can prevent averaging.

Screen-space and ray-traced ambient occlusion only darken probe light in
tight creases. The probes already hold the shade of larger shapes.

A probe inside a solid gathers the light around it. Where every other probe
is hidden, such as under a ball, a share of that light keeps the shadow from
turning black. This needs a closed mesh with outward faces and a
single-sided material.

A surface only hides probes past its plane if open space lies behind it
within a cell. Round objects and steps would otherwise get spots and dark
lines. Light can therefore reach a little way around the outer corner of a
thick block, by less than a cell.

Lamps and the sun light a surface as strongly as they do in the raster
passes: a white surface facing a light of intensity 1 from a metre away has
radiance 1. Bounced light keeps its true ratio to direct light.

Escaping rays collect environment radiance. The tracer samples mip zero
of `Environment.IBL` when supplied, otherwise the procedural sky or the
uniform ambient color of the sun. `Environment.Intensity` scales this
light. A ray that first bounces off a colored surface and then escapes
needs at least two path steps. The default is three, and `Bounces` allows
one through eight. Direct sunlight still uses shadow rays. Set
`DisableSky: true` to isolate lamps and emissive surfaces. Cube lookup
uses bilinear filtering within each face, and the procedural gradient
matches the environment capture. Volumetric clouds and fog stay outside
the probe calculation.

Each updated probe traces 50 visibility rays. Six follow axes, twelve
follow edge diagonals and eight follow corner diagonals. The other 24
use slopes of 2 to 1 between axes to detect short, angled partitions. The renderer keeps the six
axis distances and up to four nearby planes confirmed by at least
two rays each within one cell diagonal. An axis-aligned partition that
misses the center ray can still be detected by two angled rays. A probe contributes less light
across any of its planes. Each blocker uses a 20-bit octahedral normal
and a 10-bit distance relative to the cell diagonal, so the history
remains 48 bytes per probe. Small blockers between rays and additional
angled walls in the same cell can still leak light.

Room bounds come from `Environment.Irradiance`. Baked light fills unvisited
cells, then computed light replaces it. Otherwise the grid covers a snapped
24 × 12 × 24 neighborhood around the first view. Low, medium and high grid
quality use 6, 10 and 16 cells on the longest axis respectively. The low
renderer preset and unsupported backends keep packet lighting. Rendering
restores the caller's irradiance pointer.

Set `cfg.RetainGISources` to allow enabling GI after asset upload with
`r.SetDynamicGI`. Retaining inputs uses extra CPU memory for mesh data and
one sampled texture mip per supported texture. Enable `Specular` for
reflections and refraction. Use `r.SetGIAbsorption` to set the RGB
attenuation coefficients of a [glass material](glass.md).

```sh
go run ./dynamicgi/cmd/room -gi automatic -out ./automatic
```

Automatic mode captures combined lighting. Use `-gi gpu` for reports or
isolated direct and indirect lighting.

## Manual mesh lighting in a game

Keep the immutable data used for uploads, keyed by renderer handles. For
example, given a baked `*assets.Mesh`, a baked `*assets.Material` and your
texture resolver, fill these maps as each asset loads.

```go
src := dynamicgi.Sources{
    Meshes:    make(map[gfx.MeshID]*gfx.MeshData),
    Materials: make(map[gfx.MaterialID]*gfx.MaterialDesc),
    Textures:  make(map[gfx.TextureID]*gfx.TextureData),
}
mesh, err := bakedMesh.MeshData()
if err != nil { return err }
id, err := r.CreateMesh(&mesh)
if err != nil { return err }
src.Meshes[id] = &mesh
// In the texture loader, register each texture under its upload handle.
// resolveTexture must return that handle when resolving the material.
texID, err := r.UploadTexture(tex)
if err != nil { return err }
src.Textures[texID], err = render.GITextureData(tex)
if err != nil { return err }

mat := bakedMaterial.MaterialDesc(resolveTexture)
mid, err := r.CreateMaterial(&mat)
if err != nil { return err }
src.Materials[mid] = &mat
```

Supply every nonzero base color, emissive and metallic-roughness texture
handle referenced by those materials. `render.GITextureData` takes the
first supplied mip, borrowing immutable RGBA8 or BGRA8 pixels or decoding
a supported BC texture once. Use the same handles in the packet. Replace
texture pointers on reload, even if the handle stays the same. In-place
pixel edits are invisible to the cache. Delete entries on unload.

Create one scene per volume.
Supply optional static SH coefficients in the volume, excluding the
dynamic lamps and emissive surfaces that the tracer will account for.
For manual CPU and GPU scenes, set `src.Sky = true` to include the
environment. Leave it off if the baseline already contains sky light.
`src.Sweeps` applies only to `Scene.ComputeFiltered`. Ordinary `Compute`
and `Update` visit each probe once after an edit.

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

Include off-camera blockers in the packet. At equal hit distances both
backends prefer the first triangle in packet order.

### Animated geometry

Automatic lighting enables `Sources.Deform`. Set this option for explicit
GPU updates to apply morph targets, skinning and transforms on the GPU.
The renderer uploads changed model matrices, joint ranges and active
weights. A shared sparse table stores each mesh's morph deltas once.
Changing the active set leaves triangle descriptors resident. The shader
applies the strongest 16 targets before blending up to four joint
influences. The tree then refits before the probes trace their first ray.

For a GPU-generated palette, supply `Sources.Skin` with its storage
buffer and increase `Skinning.Revision` when a referenced pose changes.
For other deformations, use a live position stream. Each vertex starts
with three float32 position components in object space. The example
uses 16-byte vertices. Keep the buffer alive until submission completes.

```go
src.Positions = map[gfx.MeshID]dynamicgi.PositionStream{
    meshID: {Buffer: simulationOutput, Stride: 16, Revision: simulationStep},
}
```

Use the vertex order from `Sources.Meshes`. Advance the revision when
positions change. A stream replaces bind positions before morphing and
skinning. The ocean uses this path for current wave heights. Its indirect
albedo uses the deep-water body color, since the shader uses the instance
tint and material color for wave parameters.

Both GPU buffer options enable deformation and require a GPU tree.
For CPU snapshots, remove those options and supply current CPU vertices
and joints. `Deform` alone allows a host tree on devices without GPU tree
support. Automatic lighting also keeps a host fallback if a deformation
buffer exceeds the device limit.

### Tree construction

On devices supporting 128-lane workgroups and 5 KiB of shared memory,
`Compute` constructs a stackless bounding volume hierarchy (BVH) on the GPU.
A parallel reduction finds the centroid range. The GPU sorts triangle IDs
by Morton code with packet order as the tie breaker, then builds nodes from
the leaves up. Each leaf references up to four triangles. The passes share a
queue submission with the probe update and require no CPU readback.

Triangles stay in packet order for partial uploads. With stable topology,
moving up to 64 triangles updates only their branches in one workgroup.
Larger edits recompute all bounds using the existing sort order. The next
movement after 32 refits refreshes spatial ordering. A change to the number
of instances or contributing triangles per instance rebuilds the tree.
Light-only changes reuse it. Changing a deformed mesh or its material can rebuild its descriptors.

CPU snapshots and smaller compute devices use a CPU-built BVH. This path
refits affected branches and rebuilds when total node surface area exceeds
twice its value at the last build. Both paths track shared joint palettes
and morph weights across instances.

The GPU keeps its sampling directions, baked coefficients, textures and
mesh UVs resident. Moving a mesh leaves the texture buffer untouched.
Replacing a texture repacks the shared buffer and schedules a grid update.
Adjacent edits share an upload. Highly fragmented updates coalesce into
at most 64 writes per geometry buffer. Changed lighting or geometry still
refreshes the full grid over the configured probe budget.

Run `go test -run '^$' -bench BenchmarkScenePrepare -benchmem ./dynamicgi`
to measure CPU scene preparation for 1,024 cubes with one moving object,
one changing pose or no motion. This excludes tracing and GPU uploads.

To compare tree construction and one moving cube on the same Vulkan device,
run the benchmark below. Both modes trace one eight-ray probe on the GPU.
Timing includes frame preparation, uploads and waiting for the submitted
work. Buffers and pipelines are already allocated.

```sh
GOD3_GFX_BACKEND=vulkan go test -run '^$' -bench BenchmarkVulkanProbeTree ./dynamicgi
```

Two-sided triangles use instance tint and material factors. The CPU and
GPU interpolate UVs at each hit, decode sRGB before bilinear filtering
and repeat outside the unit square. Meshes without UVs sample (0, 0).
The blue channel of the metallic-roughness map scales metallic. Roughness
does not affect diffuse transport.

Alpha masks reject hits below the cutoff. Blended surfaces use the product
of instance, material and texture alpha. The uncovered fraction transmits
light straight through without using a diffuse bounce. Each ray segment
processes up to 16 layers and blocks any remaining light at the limit.
Sun, point and spot shadow rays respect coverage and `NoCastShadows`.
For each diffuse bounce the tracer selects one surface in proportion to
its coverage and continues along a deterministic cosine-weighted direction.

## Reflected and refracted indirect light

Set `src.Specular = true` before updating a mesh scene to include specular
paths from materials supplied in `src.Materials`. Use at least two surface
hits so a reflected or transmitted ray can reach another surface. The
default keeps diffuse transport. The output of both modes is low-order
irradiance for diffuse receivers. Enable separate camera reflection rays
for view-dependent highlights.

The CPU and GPU sample one outgoing direction per hit. Smooth metals tint
the reflection with the base color. Dielectrics and clearcoat reflect a
Fresnel-weighted share of the light. Roughness, multiplied by the green
channel of the metallic-roughness map, broadens the ideal direction toward
a cosine sample on the same side of the surface. The sampling sequence is
deterministic. Increase rays per probe when narrow highlights look noisy.

For a refractive interface use `gfx.AlphaBlend`, a `GlassIOR` in [1, 3]
and outward winding. Alpha sets the covered fraction. Covered rays either
reflect or refract according to the incident and destination media. Transmission
takes the base color tint. An exiting ray beyond the critical angle reflects
internally. Each interface consumes one hit, so a closed pane and a receiver
need at least three hits. Shadow rays still use alpha and `NoCastShadows`.
See [nested glass and absorption](glass.md) for closed volumes.

Built-in wind deformation follows the same world-space field as the raster
passes. Set the material’s `Wind` coefficients and `packet.Environment.Wind`.
Bend uses vertex height after morphing and before skinning. Time changes
update a 160-byte uniform while vertex and morph data stay resident. CPU
snapshots use the same sway, bend, flutter and local tunnels.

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

### Scheduling local edits

Filtered GPU updates prioritize nearby probes after light, transform or
material edits. A move includes the old and new positions. Up to eight
distinct centers can influence the next dispatch. Broad edits and sunlight
changes keep the rolling order. At least one probe and about a quarter of
a multi-probe budget stay in age order. A single-probe budget alternates
between local edits and age order. Each sweep still covers the whole grid
because indirect paths can carry changes beyond a light’s direct range.
No update reads coefficients back to the host.

Visibility uses both the receiver and its normal-biased sample. The
offset grows from 45 to 70 percent of a cell in dense grids so a curved
receiver can reach probes just outside its surface. The receiver check
keeps its original side of the wall even when the offset crosses a probe.
When a grid node almost touches a surface, radiance rays start up to
eight percent of a cell or eight centimeters away along a measured
clear axis. The shift stops at a quarter of the distance to the opposite
blocker. Visibility stays anchored at the grid node. Small obstacles
between visibility rays remain a limitation.

Filtered interpolation uses each corner's trilinear weight and its
visibility separately. A curved surface near a cell boundary can see
only a small part of a bright corner. That corner retains its light
while it is visible. The shader fades indirect light when the weighted
mean visibility falls below 10 percent, with a 1 percent floor on the
total interpolation weight to keep a vanishing corner from dominating.
This correction reuses the same eight probes and leaves the shadow
edge and direct lighting in place.

Use the [native graphics checks](../cmd/qualify/README.md) to test dark
spots on the sphere, shadow contrast, colored reflections and light leakage
on Vulkan, DirectX 12 and Metal. To run just these tests from the render
module, set `GOD3_GFX_BACKEND` to `vulkan`, `dx12` or `metal` and select the
matching prefix. For example, on an Apple silicon Mac run

```sh
GOD3_GFX_BACKEND=metal go test -count=1 -run '^TestMetal(AutomaticRoom|MeshLighting|GIReceiverVisibility|DiagonalPartition)$' -v . ./dynamicgi/cmd/room
```

To verify live vertex streams, wind, animated triangles, motion history and
the fallback for devices that cannot build the probe tree on the GPU, run

```sh
GOD3_GFX_BACKEND=metal go test -count=1 -run '^TestMetal(DeformationStream|DeformStreams|WindDeformation|PosePlaybackGI|PosePlaybackMotion|PosePlaybackHostTree)$' -v . ./dynamicgi
```

## Automatic geometry and faster lighting transitions

Two independent options tune the work done by the automatic renderer.

```go
cfg.DynamicGI = render.GIConfig{
    Enabled: true, Quality: "low", Rays: 24, Bounces: 2,
    AutoProxies: true, ProbeBudget: 16, BurstProbeBudget: 32,
}
```

An authored `FramePacket.GIProxies` list takes precedence. Otherwise
`AutoProxies` reuses the coarsest baked LOD for eligible rigid geometry.
For a single-submesh model with at least 256 triangles and no baked LOD,
it clusters connected interior edges once in local space. It pins open
edges, checks winding and keeps the original if total area changes by
more than 15 percent or savings fall below 20 percent. The result shares
the source vertices and UVs. Moving rigid instances reuse the same index
list. Animated meshes, translucent and masked surfaces, wind and live
vertex streams retain full geometry. Author a custom model for thin
interiors or highly detailed scenes where an approximate surface could
leak light. The first use includes CPU generation cost.

`BurstProbeBudget` raises the update limit for one sweep after a sun
direction change of about ten degrees or a substantial change in sun or
aggregate lamp color and intensity. The comparison spans up to eight
updates. A new large change extends the sweep. Further visits up to
`Sweeps` use the regular budget. A zero burst budget leaves the usual fixed limit in place.
`renderer.GIWork()` reports the latest budget, counts of authored and
simplified instances, and estimated triangle savings.

Use `GOD3_GFX_BACKEND=vulkan go test -run 'TestGIProxy|TestGILightingBurst|TestVulkanGIProxyBurst' .`
from the render module to check seams, moving instances, shared cutout
materials, probe scheduling and explicit proxy precedence.
