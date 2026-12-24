# Camera looks

These effects are fields of `gfx.PostProcess`, next to the exposure and grading of [post-processing.md](post-processing.md). So they go into `SetPostProcess`, blend from volume to volume, and work per view, with every anti-aliasing mode, render scale and HDR output.

- Each is off until its strength is set. Its other fields are natural at zero, so a strength of 1 is all it needs.
- A view without any of them draws exactly what it drew before, with the same shaders and passes.
- The first use builds pipelines in the background. The scene shows without the effect for those frames. Set the look before `PrewarmBuiltins` to avoid that.
- Mirrors, portals and other extra views of the scene draw without them. The view that shows the mirror applies them once.
- Between two looks an effect that only one of them has fades by its strength and keeps its other settings.

A packet can bring volumes too: `FramePacket.PostVolumes` blend by priority after the renderer's own. In a scene, add a `gfx.post_volume` component.

`go run ./cmd/camera -out pictures` draws them all. Add `-time` for what they cost, and `-aa` to compare anti-aliasing modes. The costs below are for 1920x1080 on an RTX 3070 Ti.

## Lens flare

`Flare` adds the light that lenses throw back and forth: a starburst on each bright source, ghosts on the line through the middle of the picture, and an arc across from the source.

```go
look.Flare = gfx.Flare{Strength: 1}
```

- `Ghosts`, `Halo` and `Burst` go from -1 (none) to 1 (twice as much). `Size` is in stops. `Color` tints it all. `Threshold` is the exposed brightness from which something counts as a source.
- The shape comes from the view's `Optics.Iris`: its blades cut the ghosts and give the rays (an odd number gives twice as many), `Squeeze` makes them narrow, `CatEye` clips them to the side. Without an iris it is one of eight slightly round blades.
- The sources are found in the picture. So a flare fades with what clouds, fog, smoke or a wall leave of its source, over the source's own width. A source outside the picture makes none.
- The twelve strongest sources show. The light of the next one is taken off them, so that a source which joins or leaves does not pop.
- The sky draws the sun much darker than it is. The flare makes up for that where the disc shows.
- The arc is not the halo of `gfx.SkyOptics`: ice in the air makes that one, around the sun, and the lens this one, on the other side. Both can be on.

It took 0.26 ms with the sun in view.

## Halation

`Halation` is the red-orange glow around bright edges on film. Light passes the film, reflects from its back and exposes the red layer again. Bloom is wider and has the colour of the light, so use the two together.

`Radius` is a share of the picture's height, so the glow keeps its size at every resolution. The bright area itself does not turn red. It took 0.10 ms.

## Local exposure

One exposure cannot show both a dark room and the street in its window. `LocalExposure` lightens dark areas and darkens bright ones, and leaves the contrast of the details in them as it was.

```go
look.LocalExposure = gfx.LocalExposure{Shadows: .5, Highlights: .5}
```

- `Shadows` and `Highlights` are how much of the way to middle grey an area moves. Middle grey itself stays, so set the picture's exposure first.
- `Detail` above 0 strengthens the local contrast, below 0 it weakens it.
- The area around a pixel counts only where it is about as bright as the pixel (a bilateral grid, one step per EV). So no halo forms along the window's frame.
- It works after the automatic exposure and before the tone curve. Bloom, flare and halation do not change it.

It took 0.19 ms.

## Hot air

Air of uneven heat bends light: the shimmer over a fire, a road in the sun or behind an engine. It is not a field of the look but part of the scene, as it has a place in it.

```go
packet.HeatVolumes = append(packet.HeatVolumes, gfx.HeatVolume{
	Shape:     gfx.FogCylinder,
	Transform: mgl32.Translate3D(0, 2, -5).Mul4(mgl32.Scale3D(1.5, 3, 1.5)),
	Strength:  1, // 0.2 for hot asphalt
	Edge:      .5,
	Offset:    mgl32.Vec3{0, 1.2 * seconds, 0},
})
```

- **Volumes** are boxes, ellipsoids or cylinders. `Size` is how wide the ripples are, `Edge` fades the heat in from the surface and `Falloff` weakens it upward. `Offset` makes the air rise. A view draws the nearest `gfx.MaxHeatVolumes` in it.
- **Particles** carry heat with `ParticleLook.Heat`, times the alpha of their colour. With the blend `gfx.ParticleUnseen` nothing but the shimmer shows. Billboards and GPU emitters both work; mesh particles have none.
- In a scene, add `gfx.heat_haze` to an entity. Its `Flow` moves the air with the time of the simulation.
- Things in front of the air stay still, and what stands right behind it hardly moves.
- Far away, ripples smaller than a few pixels give way to wider ones, so they do not flicker.
- Particles and glass count as being as far as the opaque scene behind them, so the air also bends those in front of it.

At full strength over a whole street it took 0.22 ms, and 0.12 ms for a fire of 110 hot particles and one volume.

## Colour tables

A colour table is a look made in a grading program and saved as a `.cube` file. Bake it with the assets, or read it with `gfx.ParseCube`, then give it a name:

```go
table, err := gfx.ParseCube(data)
if err != nil {
	return err
}
if err := r.SetColorTable("dusk", table); err != nil {
	return err
}
look := gfx.PostProcess{Tables: gfx.TableMixes{{Table: gfx.ColorTableOf("dusk"), Weight: 1}}}
```

**Colour space.** The table gets the finished picture and returns the finished picture: Rec. 709 primaries, the sRGB transfer curve, 0 for black and 1 for white, after exposure, the tone curve and the other grading. That is what a grading program exports for footage in "sRGB" or "Rec. 709". A table for log footage of a camera does not fit, as the renderer has no log picture to give it.

- Files may hold a 1D table of up to 65,536 entries, a cube of up to 256 a side, or both. `DOMAIN_MIN`, `DOMAIN_MAX` and the input ranges of DaVinci Resolve work. Colours outside the domain take the colour at its edge.
- The cube is interpolated in tetrahedra, so greys stay grey. A cube finer than 129 a side is resampled to 129.
- A look mixes up to `gfx.MaxTableMixes` tables. What their weights leave to 1 keeps its colour. Volumes that overlap mix their tables, and leave out the faintest beyond that number.
- HDR displays use the table for everything up to paper white. Brighter light keeps its brightness and takes the hue and saturation that the table gives to the same colour at full strength.
- All tables together may hold 128 MB. A cube of 33 a side takes 0.3 MB.

One table took 0.08 ms.

## Stylised looks

Four looks redraw the picture. They combine with each other, with the grading and with the tone curve, and are drawn in this order. Their sizes are pixels of a picture 1080 high, so a look keeps its proportions at every resolution.

```go
painting := gfx.PostProcess{Painterly: gfx.Painterly{Strength: 1}, Ink: gfx.Ink{Strength: .8}}
sketch := gfx.PostProcess{Ink: gfx.Ink{Strength: 1, Hatching: 1, Paper: 1}}
comic := gfx.PostProcess{Ink: gfx.Ink{Strength: 1, Width: 2.4}, Halftone: gfx.Halftone{Strength: 1}}
console := gfx.PostProcess{PixelArt: gfx.PixelArt{Strength: 1, Size: 6, Levels: 7, Dither: .8}}
```

- **Painterly** replaces detail by strokes of colour that follow the shapes, and keeps edges sharp. `Size` is the radius of a stroke. `Stretch` makes strokes along edges longer or rounder.
- **Ink** draws lines around things and on creases, from the depth of the scene. `Creases` chooses how sharp a fold must be: 35 degrees at 0, 8 at 1, none at -1. `Hatching` fills the shade with up to three layers of strokes. `Paper` fades the colours to white, and `Fade` ends the lines at a distance.
- **PixelArt** draws large pixels. `Levels` limits the steps of each channel and `Dither` hides them in a pattern.
- **Halftone** prints with dots of cyan, magenta, yellow and black, or only black with `Mono`. The picture gets a little lighter, as dots look darker than an even colour. Lines finer than the dots stay whole.

They stay calm in motion. Painting and ink come before the temporal anti-aliasing. Strokes of the hatching lie on the surfaces in the world, and their number adapts to the distance. Dots and large pixels move with the middle of the picture as the camera turns, or as a parallel camera moves.

Limits:

- Ink sees shapes only, not normal maps, textures or glass. For lines around chosen objects use `Renderer.SetOutlines`, and for flat shading `ToonSteps` of a material.
- The strokes on something that moves stay in the world, so it moves through them.
- With painting or ink, temporal anti-aliasing treats transparent surfaces as part of the scene behind them. Fast glass can leave a faint trail.
- On HDR displays, dots and paper are as bright as paper white.
- A frame generator installed with `SetTemporalAdapter` gets the picture before dots and large pixels.

| Look | GPU time |
| --- | --- |
| Painterly | 1.43 ms |
| Lines and hatching | 0.26 ms |
| Large pixels | 0.13 ms |
| Lines and dots | 0.44 ms |

## In a scene

`gfx.post_volume` is a box, a sphere or, without a size, the whole world. Its entity's position is the middle and its scale stretches it. It has a field for each setting of a look but `Halation.Threshold`. `Table` is the GUID of a `.cube` file among the assets. Until the file is loaded, the volume draws without it.
