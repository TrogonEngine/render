# Traced lighting

`Environment.LightTracing` traces the light of each pixel instead of drawing it.
It is off by default and then costs nothing.

```go
packet.Environment.RayTracing = true
packet.Environment.LightTracing.Mode = gfx.TracedFull // or gfx.TracedDirect
```

- `TracedDirect` traces the sun and the lamps that reach visible surfaces. Each
  pixel picks among all lamps of the packet, up to 4096, so many lamps with
  shadows cost little more than a few. Ambient light and reflections stay as
  they were.
- `TracedFull` path traces the whole picture: direct and bounced light,
  reflections, glowing surfaces, sky and glass. It replaces screen-space and
  probe light, traced reflections and pixel GI.

`Renderer.LightTracingActive(view)` reports what the last frame did. The raster
lighting stays while the pipelines are being built, and for good where the mode
cannot run: without ray tracing, with multisampling, in orthographic views, on
GLES and in the browser. Hardware ray queries (build tag `trogon_rayquery`,
`Config.HardwareRayQueries`) are used when available and not required.

Try it:

```sh
go run -tags trogon_rayquery ./cmd/rays -scene gallery -light full
go run -tags trogon_rayquery ./cmd/rays -scene market -light direct -lamps 800
```

## How it works

1. A raster pass stores each pixel's material at full texture detail.
2. `cs_direct` finds the light that arrives straight from the sun and one lamp.
   `cs_path` follows one path further.
3. `cs_accumulate` blends the samples with the pixel's history. Reflections
   follow their mirror image. A difference that noise cannot explain, or a lamp
   that was switched, shortens the history.
4. Five filter passes smooth each pixel over its own surface, guided by the
   variance left (Schied et al. 2017).
5. A fullscreen pass multiplies the light by the surface's colour and adds it to
   the picture, so texture detail is never blurred.

## Choosing among many lamps

Reservoirs hold one lamp and one point on it (Bitterli et al. 2020). Each pixel
draws eight candidates by power, keeps one, checks that it is visible, and then
combines it with the reservoirs of the last frame at the same place and at two
places near it. The weights count only reservoirs that could have held the
sample, shadows included, so a still scene has no bias. The older surfaces are
tested against the present scene: after something moves, the first frames can be
slightly off.

`TestReservoirMean` compares the mean of 3000 frames with every lamp evaluated
at every pixel, for 160 lamps: 0.4% apart. Reuse cuts the error of a single
frame from 1.06 to 0.45. `LightTracing.NoReuse` turns it off.

## The network

`LightTracing.Neural` replaces the five filter passes with a trained network. It
is optional: it cleans up noise better, above all within the first frames, in
glass and where many lamps shine, but takes longer.

A network of 2866 weights (11 KB) looks at each pixel and its eight neighbours.
For each of five filter passes it chooses how strongly differences in brightness
and in four learned features stop the smoothing. It cannot invent detail: every
pixel stays an average of traced samples from its own surface. The idea is from
Isik et al. 2021, *Interactive Monte Carlo Denoising using Affinity of Neural
Features*.

Measured against the reference tracer on ten scenes outside the training set:
the four of `cmd/rays` and six random rooms. PSNR is taken after a tone curve,
higher is better.

| Frames gathered | Filter | Network |
| --- | --- | --- |
| 1 | 30.3 dB | 32.4 dB |
| 4 | 32.9 dB | 34.6 dB |
| 16 | 34.1 dB | 36.6 dB |
| 48 | 36.5 dB | 37.6 dB |
| 24, moving camera | 34.4 dB | 34.9 dB |

Over all 50 cases PSNR rises from 33.6 to 35.2 dB, structural similarity from
0.907 to 0.926, and relative squared error falls from 0.023 to 0.018. The network
has the higher PSNR in 47 cases and the lower relative error in 43. It gains
nothing where glass or many small lamps meet a moving camera: there its relative
error is a little higher (0.27 against 0.26 in `optics`, 0.036 against 0.029 in
`market`). The six rooms come from the same generator as the training rooms, with
other seeds. The pictures were 480 x 270, one room 200 x 112, and
anti-aliasing was off.

At 1920 x 1080 it costs 2.6 to 4.7 ms more than the filter, and 36 bytes per
pixel. It reads `Environment.Exposure` to judge what is bright, so with automatic
exposure that value should be near the usual one.

Package `pathdenoise` holds the weights and a trainer in plain Go. The training
pictures are 200 random rooms, whose answers come from the reference tracer. None
of the scenes above is among them. To make the weights again (about 20
minutes of rendering and 25 of training) and to judge them:

```sh
go run -tags trogon_rayquery ./cmd/rays -train pathdenoise/weights.bin
go run -tags trogon_rayquery ./cmd/rays -judge -rooms 6 -width 640 -height 360
```

The pictures take 2.1 GB and stay in the folder that `-pairs` names, so an
interrupted run goes on where it stopped. The rounding of another GPU or
processor gives slightly different weights.

## Accuracy and cost

With a long history and enough bounces the picture settles within 1% of the
reference tracer (`ReferenceSettings.Scene`) in total and 1.5% over small
blocks. `TestPathReference` and `TestPathGlass` check this.

GPU time of the mode at 1920 x 1080 on an RTX 3070 Ti with hardware ray queries,
and of the whole frame:

| Scene of `cmd/rays` | Mode | Traced light | Frame | Raster frame |
| --- | --- | --- | --- | --- |
| gallery: sun, 2 lamps, glass | direct | 9.3 ms | 17.5 ms | 8.9 ms |
| gallery | full, 3 bounces | 22.4 ms | 23.4 ms | 8.9 ms |
| market: 480 lamps | direct | 6.0 ms | 23.8 ms | 25.6 ms |
| market | full, 3 bounces | 9.6 ms | 10.9 ms | 25.6 ms |

The raster frames include traced ambient occlusion and reflections, which
`TracedFull` does not need. Memory is 128 bytes per pixel: 265 MB at 1920 x 1080.

## Limits

- Materials with `NoCastShadows` let traced light pass, so a bulb can surround
  its lamp. Mirrors and bounced light still see it.
- A view of more than about 2.2 million pixels keeps its raster lighting: the
  working memory must fit into one buffer, and the device allows 256 MB. At
  2560 x 1440 or above, render at a lower scale and let the upscaler finish.

- One path per pixel is noisy. Light needs about half a second to settle after
  a cut, and glass stays grainy while the camera moves.
- History follows the camera, not moving objects.
- Paths see each instance's material and textures, but not custom shaders, whose
  surfaces keep their raster lighting. Particles and blended surfaces other than
  glass are drawn over the picture and do not appear in reflections.
- Lamps have no visible shape. Give one a glowing mesh whose material sets
  `NoCastShadows`, or place the light just outside the mesh.
