# Water and weather

Advance a WeatherCycle on simulation ticks with the active Forecast. Apply
to a fresh packet once after setting the primary camera. The sun, sky
radiance, exposure, clouds, fog, wind and GPU precipitation use this one
forecast. Enable DynamicGI when creating the renderer to propagate sky
and sun changes through its probe budget. Preserve the cycle's wetness,
puddles and snow with a simulation checkpoint for replay. The built-in
opaque PBR shader distributes coverage by surface orientation and world
position. `Climate.Rain` controls current rainfall independently of the
retained `Wetness` and `Puddles`. Set rain to zero to stop new ripple
motion on a wet surface. The shader estimates low spots from world-space
noise and fades ripples between 5 and 13 metres. For downhill flow, use a [local catchment](simulation.md#storms-and-retained-surface-water).

## Puddle reflections

Set `p.Environment.Climate.PuddleReflections` from 0 to 1 after applying
the weather cycle. The default of zero disables screen-space reflections.
The camera must be above water with positive `Climate.Puddles` or locally accumulated standing water.
Wetness alone leaves a damp sheen. The opaque lit shader masks standing
water by exposure, snow cover, slope and metallic response. It stores
the water film in the main HDR target as alpha above one.

For each eligible pixel, the post shader traces up to 36 metres against
the view depth buffer in 18 projected steps. Five bisections refine the
first crossing. A short vertical filter softens bright reflections.
Grazing angles reflect more light. Occluded objects, offscreen objects
and geometry without a depth sample cannot produce reliable hits.
Near image edges and depth discontinuities the result fades back to the
material's existing lighting. This path uses the current frame and
requires no extra scene render or planar reflection texture.

## Shelter

Use the [weather exposure output](graphics.md#weather-exposure) on a
material to mask the surface response. Falling drops are separate.
`WeatherCycle.Apply` already appends camera-centred GPU precipitation.
For a bounded scene with explicit overhead cover, supply the climate
directly and use `RainField` in place of that emitter.

```go
p.Environment.Climate = gfx.Climate{Rain: .8, Wetness: .6, Puddles: .55, Seconds: seconds}
p.Environment.Wind.Velocity = mgl32.Vec2{1, .33}
rain := render.RainField{
    Min: mgl32.Vec3{-4, 0, -12}, Max: mgl32.Vec3{4, 8, 12},
    Count: 1200, Seed: 58,
}
err := rain.Append(p, func(x, z float32) float32 {
    if x > 2 && z > -2 && z < 2 { return 2.7 } // awning
    return 0
})
```

The callback supplies the highest exposed surface under each drop.
Passing nil uses the field floor. A height at the top of the field or
higher hides all rain there. The CPU samples vertical columns, so a
fast sideways drop can cross the edge of an overhang. The spray and
ripple shading are separate approximations. Reusing the same seed,
time, bounds, wind and surface produces the same frame.

## Ocean

Create one Ocean. Supply terrain height in OceanFrame.Bed and trace a
channel from upstream to the sea using WaterNode widths and levels. Widen
a constant-level section to form a lake. The mouth must equal Center.Y.
Channel and Wake positions are packet XZ. Sample Surface for buoyancy and
supply up to 32 object wakes per update. A stationary wake is an expanding
ring. Surface excludes wind swell. After a successful Append, call
`ocean.HeightAt(x, z)` for the displaced surface in packet space.
It interpolates the CPU triangles before optional GPU ripple detail and
returns false outside the mesh. Sample opposite ends of a hull for pitch
and roll.

For a curved track, use a short moving wake behind the boat and leave
stationary disturbances at past stern positions. Advance their age in
seconds on the simulation clock. Each ring expands at 1.4 metres per
second. Remove disturbances after fading them out. Keep their packet
coordinates in sync with origin shifts. For example, sampling the stern
four times per second for four seconds requires sixteen positions in
addition to the moving source.

The ocean mesh uses wave steepness to add foam to the existing breaker
shading. Opposing waves can cancel in height while leaving turbulence.
Each worker limits evaluation to the rows and columns within reach of
the waves, including the adjacent samples needed for the surface normal.

For calm bays, set `OceanConfig.ReflectionSize` to the desired width in
pixels (64 through 4096). A width of 1024 gives a 1024 × 512 HDR reflection
per ocean, reused between views. Zero skips the mirrored geometry pass.
Set `ReflectInWater` on hulls, terrain and transparent instances to include
them in the mirrored view. The pass clips submerged geometry, draws solid
surfaces first, then sorts blended parts back to front. Sunlight, the sky
and a dedicated list of local lights shade the reflection. Local lamps
use the view's light budget and omit local shadow maps.

Flat water uses one plane at `Center.Y`. A channel with changing elevation
allocates a second target of the same size. Captures at the lowest and
highest levels blend according to the local surface height. This
approximates intermediate levels and can soften steep transitions.
Wave normals distort the reflection during shading.

In the main view, the displaced water also receives direct light from
point, spot, rectangle and disc sources. This works with the planar pass
disabled. Place the source at the fixture on each frame and set a range
that reaches the water. The material uses the same clustered light budget,
beam masks and shadow slots as opaque surfaces. Small, unresolved waves
broaden the highlight. Foam reflects more of the light diffusely.
An emissive mesh alone can appear in a mirror, but needs a matching
`gfx.Light` to cast light on the water.

The sky and the ocean share an upper cloud layer. The reflected direction
and its variation across a pixel determine how much cloud detail the
water can resolve.

The water receives the same cascaded sun shadows as opaque objects.
The projected penumbra grows with the distance from a sail or other
caster to the waves. Two shorter gravity waves perturb the shading
normal between the geometric swell and the fine ripples. Their
contribution fades as their wavelengths approach two pixels. The sun
reflection widens where the reflected direction changes rapidly across
a pixel. These shading effects leave `HeightAt` and buoyancy unchanged.

Call Immerse with the primary eye after
weather and before Append to blend absorption and caustics at the waterline.
Immersion is shared by views of that packet. Render cameras in different
media in separate packets. The procedural caustics use opaque scene depth.

## A wind sea

Eight swells repeat and have one mood. Set `OceanConfig.Sea` for a whole
spectrum of waves that follows the wind:

```go
ocean, err := r.NewOcean(render.OceanConfig{
    Grid: 256, Radius: 6000, WindAngle: 2.4, Workers: 4,
    Sea: &render.SeaConfig{Wind: 12, Fetch: 200e3, Seed: 7}, // m/s, metres
})
if errors.Is(err, gfx.ErrUnsupported) {
    // no desktop compute: leave Sea out
}
```

The waves are the TMA spectrum, JONSWAP corrected for depth, spread around
the wind. A longer fetch makes longer, higher waves; `Swell` lines them up;
`Chop` sharpens crests. Five square tiles of 256 samples, each on a lattice
turned by its own angle, carry waves from a few centimetres to a kilometre.
No two tiles share a period, so the sum does not visibly repeat. Waves that
fall below a vertex or a pixel become roughness, which widens the sun's path
and dims the reflection towards the horizon.

Foam appears where the waves squeeze the water and dissolves over
`FoamSeconds`. It covers the share of the sea that whitecaps do in that
wind; `Foam` scales it.

Everything else in OceanFrame works as before. The bed calms the long waves
first, then flattens troughs. Channels, wakes, hulls, ripples, reflections
and `Calm` add to the sea.

The surface depends only on the configuration, the wind angle and
`OceanFrame.Seconds`, and repeats after 1024 seconds. `render.NewSea` gives
the same waves without a renderer, for a server. `Ocean.HeightAt` computes
them on the CPU, about 3 ms for each new time, and leaves out waves shorter
than about a metre. In the tests it stays within 0.01 m + 0.4 % of the
significant wave height (RMS) of the drawn vertices up to 30 m from the
centre, and within 0.05 m + 2 % at worst. Further out the mesh is coarser
and drops short waves, so trust `HeightAt` over the picture there.

Call `ocean.Immerse(packet, frame, eye)` after Append, in place of
`frame.Immerse`, so that a crest that passes over the camera puts it under
water. With ray tracing or automatic GI, the CPU also moves its copy of the
mesh.

A sea takes 32 MB of GPU memory. On an RTX 3070 Ti it costs 0.23 ms for the
waves and 0.2 to 0.5 ms more for the water's pixels at 1920x1080.
`go run ./cmd/water -out captures -scene sea-storm` draws one.

## Coastal terrain

Use `landform.SkyView(heights, cols, spacing, radius)` to estimate diffuse
sky visibility for a row-major height grid. Spacing and radius are in
metres. Each sample integrates the highest horizon in eight directions.
Values near one indicate open sky. Use the result for ambient occlusion
so the sun can still move independently. For streamed terrain, generate
a radius-wide border from the same height source and discard the border
after evaluation to avoid seams.

## Interactive GPU ripples

To disturb the water around a dock, create a fixed patch in absolute
world XZ after `NewOcean`. The patch stays put when the camera moves
or the render origin shifts.

```go
err := ocean.EnableRipples(render.RippleConfig{
    Center: [2]float64{0, -15}, Width: 32, Grid: 128, Speed: 3,
})
if err != nil {
    return err
}
```

On the frame an object enters the water, add its packet-space impact
to the existing ocean frame. Pass each impact once.

```go
f.Impacts = append(f.Impacts, render.WaterImpact{
    Position: mgl32.Vec2{0, -15}, Radius: 1, Height: -.06,
})
if err := ocean.Append(packet, f); err != nil {
    return err
}
f.Impacts = f.Impacts[:0]
```

The GPU stores two time levels and advances a damped wave equation at
60 Hz using `OceanFrame.Seconds`. Displacement and normals are applied
to the existing ocean vertex buffer. A shoreline depth fade limits
displacement near dry terrain. Up to 64 impacts can overlap. Heights
are signed and limited to 20 cm. Choose a radius of at least one cell
and large enough for the local ocean vertex spacing. The grid accepts
16 through 512 intervals. Keep `Speed * Grid / (Width * 60) <= 0.65`.

The simulation resets on rewind, a gap beyond eight ticks or 15 seconds
without an impact. It models small surface disturbances within the
square, with damping at the edges. Use wakes for physical buoyancy.
The patch needs Vulkan compute and writable ocean vertex storage.
On `gfx.ErrUnsupported`, omit impacts and continue with ordinary water.
One additional GPU submission updates an active patch at each Append.
`Ocean.Close` releases the field. Re-enabling replaces its state.

Run `GOD3_GFX_BACKEND=vulkan go test -run 'TestVulkanRippleImpact|TestRippleValidation' .`
to check wave propagation, normal changes, rebasing and resets against
the actual water vertex buffer.
