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

## Fog volumes

`FramePacket.FogVolumes` are patches of fog, smoke or dust: boxes, spheres and upright cylinders, placed and stretched by a transform. Each has its own density, colour, soft edge, thinning with height, and noise that moves with `Offset`. Pass the wind's velocity times the time as the offset, so that a replay looks the same.

- The sun, the moon and the sky light them. So do the lights that have `Volumetric` set, tubes included. All of them keep the shadows they cast.
- The sky's light knows no walls. Set `Environment.FogVolumes.Indoors` for rooms and caves.
- Glass, particles and other blended surfaces show the fog in front of them. So does the frame's other fog.
- A view draws the nearest `gfx.MaxFogVolumes` up to `Distance`. The rest are counted in `Stats.FogVolumes`.

The fog is worked out on a grid of 160 by 90 by 64 cells that grow with distance. A cell is about a tenth as deep as it is far away. An edge or a cloud smaller than a cell is blurred, and the shadow of a thin post far away is lost. The light of the last frames is blended in, so a light that goes out fades from the fog over some ten frames.

28 volumes took 0.3 ms at 1920x1080 on an RTX 3070 Ti, most of it the same for one volume. The grid takes 30 MB per view from the first volume on. Reflections, ray-traced or not, do not show the volumes. A sun with ray-traced shadows lights them without shadows. Water and materials with a shader of their own are drawn over them without fog.

## Painted clouds

`Environment.CloudCover` draws clouds where a `gfx.CloudMap` says. A texel holds coverage, type, height and rain, and the map covers `Size` metres of the world. Paint it from code with `Paint`, fill `Texels` yourself, or read a picture with `gfx.CloudMapFromImage`: red is coverage, green type, blue height, and transparent pixels are wet. Raise `Version` after a change. Paint type and height a little past the edge of the coverage in a picture, as they are blended between texels.

- Types run from `CloudStratus` over `CloudCumulus` and `CloudCumulonimbus` to `CloudCirrus`. The first three fill the layer from `Base` up, each as high as its type and the height of the texel allow. Cirrus is a thin sheet above them.
- The sun, the moon and the sky light the clouds, with the colours that the physical sky gives them at their height. They stay lit after sunset on the ground.
- Their shadow falls on everything that the sun or the moon lights: surfaces, water, particles, both kinds of fog and the hits of rays. `Shadow` weakens it.
- Reflections, ambient light and rays that miss the scene see the clouds in the capture of the sky. It is taken again when they have moved by some 60 metres.
- Rain hangs under the clouds as grey shafts. `CloudCover.At` tells a game how hard it rains at a place, for drops, puddles and sounds.
- Pass the wind's velocity times the time as `Offset`, and a slow count of metres as `Churn`.

With a map set, the frame's `Clouds` layer is not drawn. Without one it looks as it always did.

The clouds took 0.4 to 0.5 ms at 1920x1080 on an RTX 3070 Ti, and their noise takes 11 MB. They are marched at half the resolution and gather detail over some ten frames, so a very fast flight through them looks soft. Orthographic views do not show them. The low preset takes half the steps.

## Lightning

The game triggers a stroke of lightning by adding a `gfx.Strike` to each packet, with its `Age` in seconds, until `Done`. Everything else follows from its fields: the shape of the bolt and its one to five flashes come from `Seed`. Rewinding, replays and other players see the same strike.

- The bolt grows down for `gfx.StrikeLeader` seconds, then flashes. Its top hides in the painted clouds. `NoBolt` keeps it a flash inside them.
- The clouds around `From` glow from inside, painted ones and the `Clouds` layer.
- The flash lights surfaces, water, particles, both kinds of fog and the hits of rays, with shadows. It takes the place of the packet's `Moon` while it is the brighter one, so the moon's own light is missing for that moment.
- `Thunder` returns when a listener hears it, for how long, and how loud. The renderer plays no sound.
- `Soft` replaces the flicker with one slow swell. Offer that to players: repeated flashes can cause seizures.

Add each strike a second before it happens, with a negative `Age`. The renderer uses that second to build pipelines and the maps for the shadows.

`environment.Storm` triggers strikes at random times over a region, or only where a `CloudCover` rains. It keeps no state: `Append` fills a packet for a time, and `Between` lists the strikes of a frame so that the game can queue their thunder.

A strike cost 0.15 ms at 1920x1080 on an RTX 3070 Ti, in the clouds that it lights. A view draws at most `gfx.MaxStrikes` at once. Reflections show the lit clouds but not the bolt.

## Rainbows and halos

`Environment.Optics` adds what drops and ice crystals do to the light of the sun and the moon. The renderer traces rays through both once, in the background, so the places, colours and brightness come from physics:

- A rainbow of 42 degrees stands around the point opposite the light, with a fainter one of 51 degrees, colours reversed, and Alexander's dark band between them. It shows where the light falls on rain: the rain of a `CloudCover`, or `Rain` in the air all around. It stands in front of hills too. With the sun more than about 42 degrees up there is only what lies below the horizon.
- A halo of 22 degrees stands around the light, with a sun dog on each side at the height of the light. The dogs move outward as it climbs and go at 61 degrees. It shows where a `CloudCover` has cirrus, or everywhere with `Ice`.

`Rainbow` and `Halo` are strengths: 1 is natural, 2 to 3 suits a stylised game. Both take the colour of the light, so a rainbow at sunset is red. Reflections and rays that miss the scene see them at the resolution of the sky's capture.

The rainbow cost 0.28 ms and the halo 0.05 ms at 1920x1080 on an RTX 3070 Ti. They are missing from orthographic views, hills cast no shadow on the rain, and other halos, such as the one of 46 degrees and the circle through the sun, are faint or left out.

## Aurora

`Environment.Aurora` hangs four curtains of light 100 to 300 km up, over the round planet and leaning along the magnetic field. `Pole` is the direction of the nearer magnetic pole and `Distance` how many kilometres towards it they hang: 0 puts them overhead, as in Tromsø, and 600 low over the horizon, as seen from Scotland. `Strength` and three colours set the look: the curtains, their tops, and the lower edge where they are strongest. The game advances `Time`, so replays and other players see the same.

It is behind the clouds and the hills. With an `Air` it comes out at the end of dusk; under an authored sky the game sets `Strength` by its own clock. Water, ambient light and rays that miss the scene see it through the capture of the sky, which is taken again after each 0.2 s of `Time`. Set `SkyRefreshFrames` to take it less often.

The light where a ray meets a curtain is worked out in closed form, not by random steps. So it has no noise and does not shimmer, with or without temporal anti-aliasing. It cost 0.87 ms at 1920x1080 on an RTX 3070 Ti when it filled the sky, and it is drawn at half the size of the view. Orthographic views leave it out.

## In a scene

The [scenerender](../scenerender) plugin draws all of these but lightning from components. Except for fog volumes, a world has one of each, and the first counts.

| Component | What it does |
| --- | --- |
| `gfx.air` | `Environment.Air`. The entity's height is the sea level, or with `round` its place is the planet's centre. |
| `gfx.fog_volume` | One fog volume around the entity, turned and scaled with it. |
| `gfx.clouds` | A `CloudCover` around the entity, with a texture asset as its map. The entity's height is that of the clouds' bottoms. |
| `gfx.sky_optics` | `Environment.Optics`. |
| `gfx.aurora` | `Environment.Aurora`. The entity's local -Z points to the magnetic pole. |

Wind, billows and curtains follow the time of the simulation, so they stop in a paused game and stand still in the editor. Import the map of the clouds as data, not as colour: the plugin uses its numbers as they are. Lightning is an event and not a thing, so a game's own system adds `gfx.Strike` to the packet, with `environment.Storm` if it likes.
