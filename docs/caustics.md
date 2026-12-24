# Caustics

`Environment.Caustics` shows the light that glass and polished metal focus on
other surfaces. It is off by default and then costs nothing.

```go
packet.Environment.RayTracing = true
packet.Environment.Caustics = gfx.Caustics{Photons: 1 << 17}
```

`Photons` is the budget per view and frame, up to 1<<20. `Strength` scales the
result for looks. `Dispersion` splits white light in glass that has an Abbe
number: a prism in the sun then throws a rainbow. `Renderer.CausticsActive(view)`
reports whether the last frame traced any.

```sh
go run -tags trogon_rayquery ./cmd/rays -scene table -caustics 262144 -dispersion -abbe 12
```

## How it works

1. The renderer picks up to 24 casters: solid glass (`SolidGlass`) and metal with
   a roughness below 0.35, large ones near the eye first. With them come the sun
   and the four point or spot lights that shine on them most.
2. A compute pass aims photons at each caster and follows them through up to ten
   faces, until they land on a surface that is neither. Brighter pairs of a
   light and a caster get more photons.
3. Each photon is drawn as a disc on the surface it hits. The discs' light adds
   up to the photon's, whatever their size.
4. The picture accumulates over up to 64 frames, and over 6 while a light or a
   caster moves. In a still scene the discs shrink, so edges get sharper.

It works with raster lighting and with [traced lighting](path-tracing.md). Traced
lighting otherwise lets light pass straight through glass with a tint. For the
casters and lights above, the caustics take the place of that light.

## Accuracy and cost

`TestCausticMirror` compares the light a flat mirror adds to a floor with the
analytic value: within 2% for the sun and 5% for a spot light. In
`TestCausticGlass` a ball keeps the total light on the floor within 2%.

At 1920 x 1080 on an RTX 3070 Ti, in the table scene with three casters, the
sun and a spot light:

| Photons | Raster lighting | Traced lighting |
| --- | --- | --- |
| 65,536 | +0.5 ms | |
| 262,144 | +0.7 ms | +1.0 ms |

Memory is 32 bytes per pixel and 32 per photon, or 75 MB with 262,144 photons,
and 8 bytes per pixel more with raster lighting.

## Limits

- Only surfaces seen directly show caustics. Reflections, and views through
  glass, do not.
- Area lights, glowing surfaces and the sky cast none.
- With raster lighting, a lamp's shadow map leaves glass out unless
  `Config.TransparentShadows` is set. Set it, or lamps light the floor behind
  glass twice.
- Casters larger than 20 m in radius are skipped: their photons would be too
  sparse.
- Views with multisampling, orthographic views, GLES and the browser have none.
