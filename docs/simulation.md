# Local weather, water and smoke

For water that splashes and pours, see [liquids](liquids.md).

Set the capacity of each field when creating the renderer. A zero grid size leaves that field disabled. Changes to simulation state belong between frames, on the render thread. Draw multiple views from the same state.

```go
cfg := render.Config{
    GroundGrid: 64,
    SmokeGrid: 32,
    RayReservoirs: true,
    AntiAliasing: render.AATemporal,
}
r, err := render.New(device, cfg)
if err != nil { return err }
```

[Reflection sampling](lighting.md#sampling-lights-in-mirrors) also needs ray tracing enabled on the packet. Smoke needs desktop compute. If creation reports `gfx.ErrUnsupported`, try the same configuration with `SmokeGrid` zero and omit smoke updates. See the graphics guide for [layered materials](graphics.md#relief-and-layered-finishes) and [seasonal foliage](graphics.md#seasonal-foliage).

## Storms and retained surface water

Use one `Catchment` per simulated terrain patch. The renderer displays one patch at a time. It reserves 16 bytes per column up to `GroundGrid²`. Side lengths from 2 to 512 are supported. The CPU grid uses closed boundaries. Water reaching an edge stays inside, so include low ground where runoff can collect.

This example gives the terrain a one percent slope. The minimum XZ point is the **centre of the first sample**. Supply the same terrain heights used by the scene.

```go
const n = 64
columns := make([]render.WaterCell, n*n)
for i := range columns {
    columns[i].Bed = .005 * float32(n-1-i%n)
    columns[i].Exposure = 1
}
basin, err := render.NewCatchment(mgl32.Vec2{-16, -24}, .5, n, columns)
if err != nil { return err }
storms := []render.Storm{{
    Center: mgl32.Vec2{-7, -10}, Radius: 8, Cover: 1, Rain: .9,
}}
```

Move a storm by updating its centre on the simulation clock. Use up to four cells. `Forecast.At` returns the strongest local rain, snow and cloud cover after radial falloff. Set exposure to zero under shelter. Water can still arrive there from uphill.

```go
// Once per tick. The last argument is evaporation in metres per second.
storms[0].Center[0] += .4 * dt
if err := basin.Step(dt, forecast, storms, .00001); err != nil { return err }

// After applying the background WeatherCycle to a fresh packet.
if err := r.SetLocalWeather(basin, storms, packet.Sun.Direction); err != nil {
    return err
}
rain := render.RainField{
    Min: mgl32.Vec3{-16, 0, -24}, Max: mgl32.Vec3{15, 9, 7},
    Count: 4096, Seed: 42,
}
if err := rain.AppendStorms(packet, terrainHeight, storms); err != nil { return err }
```

For local precipitation only, leave background rain and snow at zero. `WeatherCycle.Apply` already emits background particles. Pass roof heights to `AppendStorms` for shelter. `Count` bounds each precipitation type separately. Set `Snow` for flakes and `Cover` for the local cloud bank. A cloud layer with positive thickness, density, coverage and shadow strength enables projected shadows. The camera and the sun use the same 3D density distribution.

`Step` accepts up to one second and subdivides for gravity waves. Full rain or snow deposits 1 mm of water equivalent per second. Snow melts above freezing. The solver transports water and foam through grid faces, limiting total outflow to the amount available. `Pour(x, z, depth)` adds water at integer grid coordinates. `Snapshot` returns independent columns, including the current flow. Save these with side, spacing, minimum, simulation clock and storm positions. Pass saved columns to `NewCatchment` when loading.

The built-in PBR material samples surface coverage within 18 cm of the bed. Other surfaces use the global climate. The material graph's weather exposure still applies. To enable standing-water reflections, set `packet.Environment.Climate.PuddleReflections` above zero.

## Gates and currents

`Catchment.SetBarrier` closes or opens a horizontal or vertical run of interior cell faces. Endpoints are grid corners, from zero to the side length inclusive. Closing a gate zeros the normal flow across it and preserves water depth. Its state is stored in `WaterCell.Blocked` and travels with `Snapshot`. These barriers are impermeable at all depths. Render a matching wall to hide the difference in level.

```go
// Stop flow across the entire line between rows 31 and 32.
if err := basin.SetBarrier(0, 32, n, 32, true); err != nil { return err }
// When a gate breaks, open only the middle eight faces.
if err := basin.SetBarrier(28, 32, 36, 32, false); err != nil { return err }
```

`basin.Current(x, z)` samples the horizontal velocity in metres per second. Dry cells and points outside the grid return zero. Pass the result to `plant.StepWithCurrent(dt, sweeps, velocity, submergedFraction)` to combine water drag and contact in one spring step. Save both `StemBend.Lean` and `StemBend.Velocity` to resume movement after a reload.

## Shorelines and caustics

Set `OceanFrame.Water = basin` before calling `Surface`, `Immerse` or `Ocean.Append`. Use the same catchment in `SetLocalWeather`. The patch supplies local elevation and bed depth, with the channel or ocean outside it. Match water levels along submerged edges to avoid a step. Keep the field unchanged until the ocean workers finish. Shift `basin.Min`, storm positions and emitters together on an origin change.

For a bounded pool, set `OceanConfig.CellSize` to the sample spacing and omit `Radius`. The uniform mesh extends half the grid width on either side of `OceanFrame.Center`. Use an odd number of columns per side, for example 81 samples with `Grid: 80`, to place a vertex on every sample. Centre the mesh halfway between the first and last samples. Leave `Amplitude` at zero to follow the simulated heights exactly on wet cells. Small positive values add wind waves.

`Catchment.Caustics` refracts the directional sunlight at each wet column using a water index of 1.333. It traces to the terrain, applies Fresnel transmission and absorption and distributes energy among the four nearest receivers. The renderer uses the resulting irradiance for direct light on the bed and the shallow-water colour. Paths end at 80 metres or the patch edge. This samples the simulated height field at grid resolution. Wind detail, GPU ripples, submerged props and multiple scattering are outside the solver. Outside the patch, underwater views retain the procedural effect.

Call `SetLocalWeather(nil, nil, packet.Sun.Direction)` to remove the patch and storm overrides.

## Volumetric fire and smoke

A single moving cube can contain up to eight spherical sources. A grid of 32³ cells uses 2 MiB for the two simulation buffers. Each side can have 8 to 64 cells. Keep sources at least one voxel wide and away from the outermost layer, which vents the volume.

```go
step := render.SmokeStep{
    Min: mgl32.Vec3{-2, 0, -6}, Width: 4, Seconds: 1.0 / 60,
    Wind: mgl32.Vec3{.3, 0, 0},
    Sources: []render.SmokeSource{{
        Position: mgl32.Vec3{0, .5, -4}, Radius: .38,
        Density: 3, Heat: 8, Updraft: 2,
    }},
}
if err := r.StepSmoke(step); err != nil { return err }
```

Advance once per simulation tick, at most 0.1 seconds per call. Set heat to zero for cool smoke. Remove the sources and keep stepping to let a plume dissipate. A width change or `Reset` clears history before injection. A zero `SmokeStep` hides the volume and retires its history.

The compute passes advect velocity, smoke and heat, add buoyancy and wind, then estimate pressure with seven Jacobi iterations and subtract its gradient. Tone mapping integrates extinction, scattering and emission up to the opaque depth. Opaque surfaces hide the volume but do not obstruct its flow. Fire emission does not create a scene light. Add a packet light to illuminate nearby objects.

## Several fires and plumes

`StepSmoke` drives one cube that tone mapping draws over the finished picture. `NewSmoke` makes as many independent ones as `Config.VolumeMemory` holds, and draws them inside the scene. Use it for a new game.

```go
fire, err := r.NewSmoke(render.SmokeConfig{Grid: 64})
steam, err := r.NewSmoke(render.SmokeConfig{Grid: 48, Look: gfx.Volume{
    Albedo: mgl32.Vec3{.96, .96, .97}, Anisotropy: .4, Density: 1.5,
}})

// Once per tick, with the same SmokeStep as above.
if err := fire.Step(step); err != nil { return err }
// Once per frame.
fire.Append(packet)
steam.Append(packet)
```

A smoke is a `gfx.Volume` of the packet, like the [volumes of OpenVDB files](volumes.md), and follows the same rules:

- Volumes that overlap are marched together, so neither pops in front of the other. Glass, water and particles inside a volume are drawn between slices of it.
- Each volume takes sunlight, skylight and the eight strongest local lights through all the others, and shades the scene below it. Fire lights the smoke around it, but not solid surfaces: add a packet light for those.
- The simulation keeps small eddies alive, breaks sources up into puffs (`Turbulence`) and lets air through the sides of its cube. Leave room around the source: smoke thins out over the last tenth of the cube.
- The same steps give the same smoke on the same GPU.

A grid of 64 takes 15 MB. A frame draws up to 16 volumes and counts the rest in `RenderStats.Volumes.Overflow`. Three grids of 64 over most of a 1920x1080 picture took 1.1 ms to simulate, .5 ms to light, .5 ms for their shadows and 3.6 ms to draw on an RTX 3070 Ti; the one grid of 64 of `StepSmoke` took 4 ms. Draw time follows the pixels that smoke covers. `go run ./cmd/water -scene 03-smoke` draws the example.

## Verify

Run in the render module. The Vulkan tests check field readback, visibility, ray reuse, cloud shadows and retained snow.

```sh
go test ./surfaces
go test -run 'Test(CatchmentBarrier|LocalWaterMesh|CatchmentRunoff|RefractedCaustics|StormPrecipitation|SmokeCommands)' .
GOD3_GFX_BACKEND=vulkan go test -run 'Test(CatchmentOcean|CatchmentPixels|ReservoirReflection|VulkanSmoke|VulkanVolume|VulkanRippleImpact)' .
```
