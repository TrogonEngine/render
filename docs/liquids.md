# Liquids

A liquid is tens of thousands of particles that keep their distance, drawn as one smooth surface. Use it for what splashes, pours or fills a small pool. The [ocean](coast.md) and [surface water](simulation.md#storms-and-retained-surface-water) are for large, flat water.

```go
pool, err := r.NewLiquid(render.LiquidConfig{
    Min: mgl32.Vec3{-1.5, 0, -1}, Max: mgl32.Vec3{1.5, 2, 1}, // walls and floor
    Spacing: .04, Particles: 40000,
})
if err != nil { return err } // gfx.ErrUnsupported without desktop compute

// Once for each tick, between frames:
err = pool.Step(render.LiquidStep{
    Seconds: 1. / 60,
    Sources: []render.LiquidSource{{Position: spout, Velocity: mgl32.Vec3{0, -.2, 1.5}, Radius: .1}},
    Shapes:  []render.LiquidShape{{Type: render.LiquidSphere, Center: ball, Radius: .3, Velocity: speed}},
})

pool.Append(packet) // for each frame that shows it
```

Close it when the level ends.

## What it collides with

The box of the liquid is solid. With `Open` only its floor is, and what crosses the sides is gone. Up to 16 spheres, boxes and capsules may move between steps. Give them their velocity, or the liquid only notices where they are. A shape with `Drain` takes liquid away.

For ground of any form, pass a `Field` of signed distances when creating the liquid. `NewLiquidGround` samples a height function and `NewLiquidField` a distance function. A field does not move. Something thinner than one spacing may let particles through.

`Blocks` adds a box of liquid at once, for a wave or a tank that is already full.

## Choosing the numbers

`Spacing` decides both the detail and the cost: half the spacing takes eight times the particles. A cubic metre at .05 m is 8,000 of them. A particle takes 112 bytes, and all liquids share `Config.VolumeMemory` with [volumes](volumes.md). When the liquid holds `Particles`, further ones are lost, so give a tap that runs forever a drain.

More `Substeps` keep fast water from passing through things. More `Iterations` keep deep water from sinking into itself. `Viscosity` near 1 makes syrup.

`Look` holds the colour. `Absorption` tints by depth, `Scatter` makes the liquid milky, and `Foam` in the configuration sets how easily fast water turns white. The renderer draws up to four liquids in a frame.

## How it works

The simulation follows position based fluids (Macklin and Müller 2013). Walls count as if they were full of liquid, so the surface next to them stays level. In the tests a pool sloshes at the period that wave theory gives for its size.

Drawing takes the nearest depth of the particles as spheres, smooths it with a filter that keeps edges (Truong and Yuksel 2018), and shades the result: it bends and dims a copy of the scene, and mirrors the sky, the sun and local lights. The surface writes depth, so glass, smoke and particles sort against it, and [mirrors and portals](mirrors-and-screens.md) show it.

`go run ./cmd/water -scene 02-liquid` draws a fountain and a breaking wave. With room for 80,000 particles, on an RTX 3070 Ti at 1920x1080, a step takes about 2.3 ms and drawing 1.5 to 1.7 ms.

## On a second queue

With `Config.AsyncCompute` the steps run on the second compute queue of the card, beside the drawing of the frame. The liquid is then drawn one frame late, and each particle takes 144 bytes. It needs `gfx.FeatureAsyncCompute`, which today is Vulkan on cards with such a queue. Elsewhere the option changes nothing.

Expect little. On an RTX 3070 Ti at 1920x1080, a scene with 227,000 particles took 8.8 ms from frame to frame instead of 9.1 ms, and 18.9 instead of 19.4 ms at 3840x2160. The step and the drawing compete for the same memory and arithmetic units, so each gets slower while they overlap. The option is off by default for that reason. `go run ./cmd/devicefeatures -scene async-compute -time` measures your card.

## Limits

- It needs compute on Vulkan, DirectX 12 or Metal. Browsers and the software backend report `gfx.ErrUnsupported`.
- The game cannot read the particles, so nothing floats by itself. Two runs may differ in small drops: do not use a liquid for game rules.
- It casts no shadow or caustics, mirrors the sky but not the objects around it, and does not appear in ray-traced reflections.
- From very close, or at the edge of a thin sheet, the spheres show.
- A camera inside the liquid sees the scene without it.
