# Camera looks

These effects are fields of `gfx.PostProcess`, next to the exposure and grading of [post-processing.md](post-processing.md). So they go into `SetPostProcess`, blend from volume to volume, and work per view, with every anti-aliasing mode, render scale and HDR output.

- Each is off until its strength is set. Its other fields are natural at zero, so a strength of 1 is all it needs.
- A view without any of them draws exactly what it drew before, with the same shaders and passes.
- The first use builds pipelines in the background. The scene shows without the effect for those frames. Set the look before `PrewarmBuiltins` to avoid that.
- Mirrors, portals and other extra views of the scene draw without them. The view that shows the mirror applies them once.
- Between two looks an effect that only one of them has fades by its strength and keeps its other settings.

A packet can bring volumes too: `FramePacket.PostVolumes` blend by priority after the renderer's own. In a scene, add a `gfx.post_volume` component.

`go run ./cmd/camera -out pictures` draws them all. Add `-time` for what they cost, and `-aa` to compare anti-aliasing modes. The costs below are for 1920x1080 on an RTX 3070 Ti.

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

## In a scene

`gfx.post_volume` is a box, a sphere or, without a size, the whole world. Its entity's position is the middle and its scale stretches it. It has a field for each setting of a look. `Table` is the GUID of a `.cube` file among the assets. Until the file is loaded, the volume draws without it.
