# Outlines and debug lines

Both features draw after tone mapping, at the output's resolution. Exposure, fog, grading and temporal anti-aliasing leave them unchanged. Colours are linear RGB with opacity in the fourth component. On an HDR output, white has the brightness of `Config.Display.UI`. Both need the built-in passes and work on every backend with them, including software.

## Outlines

`Renderer.SetOutlines` draws a line around objects, for a selection, a target or an item to pick up.

```go
err := r.SetOutlines([]render.Outline{
    {Entities: []uuid.UUID{door}, Color: mgl32.Vec4{1, .5, 0, 1}, Width: 2, Hidden: .25},
    {Entities: guardParts, Color: mgl32.Vec4{1, 0, 0, 1}, Width: 3},
})
```

- `Entities` name objects by `gfx.Instance.Entity`, which the scene plugin fills in. The entities of one outline share a silhouette, so list every part of a character together. Separate outlines have a line between them, drawn around the nearer object.
- `Width` is in output pixels, above 0 and up to `render.MaxOutlineWidth` (8).
- `Hidden` is the share of the opacity kept where other geometry covers the object. Zero hides the line there and 1 shows it through walls. Transparent materials do not cover anything.

The list stays until the next call. Call `SetOutlines` between frames. A call with an equal list costs nothing and does not wake a view held by `RenderIfChanged`. An empty list removes the outlines and frees their textures.

The outline follows skinning, morph targets, wind and alpha masks. It uses the picking shaders, so custom vertex deformation in a material's own shader is not followed.

Cost grows with the square of the width. In `BenchmarkOutline`, a cube covering most of a 1920 × 1080 view on an RTX 3070 Ti added about 0.3 ms to the frame at 2 pixels, 0.9 ms at 4 and 2.9 ms at 8. Only pixels near an outlined object are searched.

## Debug lines

The [`debugdraw`](../debugdraw) package draws lines and wire shapes in the scene.

```go
lines, err := debugdraw.Register(r) // once, after render.New
if err != nil {
    return err
}
defer lines.Close()

// Each frame, before Render.
lines.Clear()
hit := debugdraw.Style{Color: mgl32.Vec4{0, 1, 0, 1}, Width: 2, Hidden: .2}
lines.Line(muzzle, target, hit)
lines.Box(lo, hi, hit)
lines.Capsule(feet, head, .3, hit)
```

Available shapes are `Line`, `Polyline`, `Box`, `OrientedBox`, `Sphere`, `Capsule`, `Circle`, `Arrow`, `Axes`, `Grid` and `Frustum`. Coordinates are those of the packet's instances. Lines stay until `Clear`, so static ones need adding only once. `Width` is in pixels at any distance and `Hidden` works as it does for outlines.

The pass keeps up to 262,144 segments. `Dropped` counts those beyond that. Call `Prewarm` with the output formats at load time to avoid compiling a pipeline when the first line is drawn. Lines draw over outlines.

## Check

```sh
go test -count=1 -run TestOutline .
go test -count=1 ./debugdraw
GOD3_GFX_BACKEND=vulkan go test -count=1 -run TestOutline .
GOD3_GFX_BACKEND=vulkan go test -count=1 ./debugdraw
```

Set `TROGON_OUTLINE_OUT` or `TROGON_DEBUGDRAW_OUT` to an existing directory to save the pictures.
