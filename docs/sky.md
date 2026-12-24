# Physical sky and weather

These features add to the authored sky, fog and clouds of [ATMOSPHERE.md](../ATMOSPHERE.md). Each is off until you set it, and builds its pipelines in the background the first time. `go run ./cmd/sky -out pictures` draws them all; `-time` prints what they cost.

## Physically based atmosphere

`Environment.Air` replaces the three authored colours with the air of a planet: molecules, haze and ozone, from the ground up to space. `gfx.Air{Density: 1}` is the Earth on a clear day.

- `Sun.Color` and `Moon.Color` become the light above the air. White of about 2.5 suits an `Exposure` of 1. The renderer reddens and dims them by the air they cross, and sets them behind the horizon.
- The sky lights the scene: ambient light, reflections, water and everything that a ray sees when it misses the scene come from one capture of it. It is taken again when the sun has moved by a tenth of a degree, or less near the horizon. `SkyRefreshFrames` spaces captures out.
- Distant geometry fades into the sky in front of it. Blended surfaces and particles do so too.
- The `Color` of fog is the share of light it scatters, from 0 to 1. The renderer multiplies it by the sky's light, so fog darkens at night by itself.
- Stars come out as the sky darkens. `Daylight.StarAngle` turns them and `Daylight.SunRadius` enlarges the sun's disc.

`Haze` is the setting to play with: 0.1 is mountain air, 5 a hazy day. Set `Scale` to give a small world a deep view; it leaves the sky's colour alone. Change the scattering strengths, `Radius` and `Thickness` for other planets. By default the planet's surface is at `SeaLevel` below the camera. For a game that goes around a planet, set `Round` and `Center`.

Package `airlight` gives a game the same answers on the CPU: `New(air)` makes the tables, `Sunlight` is the colour of the sun at a place and `Look` is the light from a direction. A change of the air itself costs some 20 ms of processor time spread over all cores. Small changes happen in the background and show a few frames later.

The tables, the sky and the veil took 0.1 ms at 1920x1080 on an RTX 3070 Ti. Mountains cast no shadow into the air: the haze in front of one glows toward a sun behind it. An `IBL` map turns the air off, as does a device without the built-in passes.
