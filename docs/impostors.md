# Impostors

An impostor replaces a distant object with one quad that shows a picture of it. `BakeImpostor` photographs the object from a hemisphere of directions. The renderer shows the picture nearest to the camera's direction. The pictures hold colour, normals, roughness, metalness, occlusion and glow, so the quad takes the scene's lights and casts a shadow.

```go
data, err := render.BakeImpostor([]render.ImpostorPart{
    {Mesh: trunk, Material: bark, Textures: render.ImpostorTextures{BaseColor: barkPixels}},
    {Mesh: crown, Material: leaf, Textures: render.ImpostorTextures{BaseColor: leafPixels}},
}, render.ImpostorConfig{})
if err != nil {
    return err
}
// On the render thread.
tree, err := r.CreateImpostor(data)
```

`BakeImpostor` uses the CPU only. Run it on a loading worker or in an asset build. Release the uploaded impostor with `DestroyImpostor`.

## Switch by distance

Give an instance the impostor's mesh and material, with the transform of the object it replaces. A `StaticCell` does the switching:

```go
cell, err := r.NewStaticCell(trees, render.CellLOD{Near: 80, Far: 95, CrossFade: true, Instances: impostors})
cell.PivotLOD = true  // each tree changes at its own distance
cell.ShadowLOD = true // shadows use the impostor too
```

`Entity`, picking, outlines, tints, rotation, scaling and mirroring work as on a mesh.

## In a scene

Add a `gfx.impostor` component to an entity with a `gfx.mesh_instance`. Its `distance` is where the picture starts to replace the mesh, in metres. The two cross-fade over the next tenth of that distance. `scenerender` bakes the picture on a worker when the entity is first drawn, once per mesh and material, and draws the mesh until it is ready. A reloaded asset makes a new picture. Entities share the picture and may have different tints and distances.

In Studio, select a model part and choose **Make impostor** in the inspector.

The mesh stays in memory. Skinned and morphing meshes always draw in full, and so does a mesh with a transparent material. While the camera moves, a scene with impostors extracts all of its meshes each frame. For thousands of objects, use a `StaticCell` as above.

## Resolution

| Setting | Default | Meaning |
| --- | --- | --- |
| `Views` | 8 | Pictures on each side of the atlas. 8 gives 64 pictures, 28 of them around the horizon, about 13° apart. |
| `Size` | 128 | Texels across one picture. Switch where the object covers fewer pixels. |

The default atlas is 1024×1024. It takes about 16 MB of video memory for its three textures, plus 5 MB if the object glows. All instances of an object share it.

## Limits

- The picture changes in one step as the camera moves around the object.
- From below the horizon, the object looks as it does from the horizon.
- The quad is flat. It can cut through objects close to it, and shadows of point and spot lights can fall across it. The sun's do not.
- Shade inside the object is an average over the sky, not the shadows of the current sun. It applies whenever the sun casts shadows, also beyond the shadow distance.
- Wind, skinning and morphs are left out. Transparent materials are refused.
- Ray tracing does not see impostors. `StaticCell` keeps full detail for it.

## Cost

4,096 palm crowns at 1920×1080 on an RTX 3070 Ti, without shadows or mesh LODs, take 11.1 ms per frame as meshes and 0.39 ms as impostors. A default bake of the crown takes about 0.1 s on 20 threads. Measure on your machine:

```bash
go test -run '^$' -bench 'Impostor' .
```
