# Mirrors, portals and screens

These show another view of the scene inside the picture. None of them traces rays, so they work on every device. Each one costs the drawing of a view of its size.

## Mirrors and portals

Add a `gfx.Portal` to `FramePacket.Portals`, or a `gfx.portal` component to an entity. The opening is a rectangle in the local XY plane, seen from its +Z side. Without an exit it is a mirror:

```go
p.Portals = append(p.Portals, gfx.Portal{Transform: wall, Size: mgl32.Vec2{1.2, 2}})
```

`Exit` leads somewhere else. What lies in front of the exit, along its +Z axis, shows in the opening. For a doorway to walk through, make two portals that name each other. When the camera's eye crosses the plane of one, multiply its pose by `Exit * half a turn about Y * Transform⁻¹`. Set `Lens.Cut` in that frame.

| Field | Use |
| --- | --- |
| `Round` | an ellipse in place of the rectangle |
| `Tint`, `Fresnel`, `Fallback` | old silver, plain glass, and the colour where no view shows |
| `Roughness` | brushed metal or frosted glass. The blur is even, not stronger for distant things |
| `Normal`, `Distortion` | waves or dents that bend the image |
| `Depth` | how often a mirror shows in a mirror, 1 to 5 |
| `Resolution`, `Range` | save time on large or distant openings |

The renderer skips an opening that faces away, lies out of the view or is behind the plane of the mirror that shows it. It draws only the part of the other view that the opening covers. A frame has at most 16 such views. The largest openings get them first. `RenderStats.Portals` counts them.

Limits:

- An opening casts and receives no shadow. Put a wall behind it if light must not pass.
- Traced reflections and bounce light do not see into an opening. Inside, the scene uses shadow maps and screen-space occlusion also when the outer view traces rays.
- Puddle reflections, smoke volumes, bloom and depth of field apply to the opening as a flat surface, not to the image in it.
- Temporal filters follow the surface of the opening. The image in a mirror gets a little softer while the camera moves.
- Several views in a frame turn off the reuse of shadow maps between frames.

## A camera's picture as a texture

`CreateViewTexture` makes a texture for a view to draw into. Any material can show it:

```go
feed, _ := r.(gfx.ViewTextures).CreateViewTexture("door camera", 640, 360)
p.Views = append(p.Views, gfx.View{Target: gfx.TargetTexture, Texture: feed,
    View: doorCamera, Proj: proj, Interval: 1.0 / 10, WhenSeen: true})
```

The picture is ready in the same frame, wherever the view is in the list. A camera may look at its own screen: there it sees the picture of the frame before. `Interval` limits how often the view draws, and `WhenSeen` skips it while no other view has the screen in sight. The texture gets new mip levels with each picture, so a small screen far away does not shimmer. The picture is tone-mapped, as a real camera's is. Give the material an emissive strength near 1.

On an entity, `gfx.screen` does all this. It shows the `gfx.camera` of another entity in place of the mesh's material.

`View.Clip` cuts a view at a plane, for a game that builds its own mirrors or cutaways. Fog on the sky is approximate there, and depth of field is off.

## Pictures from the program

`gfx.DynamicTextures` has a texture that the program rewrites, with levels made on the GPU:

```go
id, _ := r.(gfx.DynamicTextures).CreateDynamicTexture("scoreboard", 512, 256)
r.(gfx.DynamicTextures).WriteDynamicTexture(id, rgba)
```

`go run ./cmd/materials -out captures -scene mirrors` draws an example. So do the scenes `portal` and `monitors`.
