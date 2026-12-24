# Many materials in one draw

A scene with a thousand materials needs a thousand draws, because each
material has a bind group of its own. `Config.MaterialTextures` puts them in
one table instead:

```go
r, err := render.New(dev, render.Config{MaterialTextures: 4096})
```

The number is how many different pictures the table has room for, up to
65,536. A material takes the places of the pictures it uses, and two materials
with the same picture share its place.

Copies of a mesh that differ only in their material then draw with one
command, in the opaque pass, the depth pass and the shadow maps. Nothing else
in a game changes. The picture is the same to the last bit.

## When it helps

It saves work on the CPU and in the front of the GPU, so it helps scenes with
many small things: books, crates, plants, a market. In
`go run ./cmd/devicefeatures -time -scene bindless`, an aisle of 5,800 books
in 1,200 covers at 1920x1080 on an RTX 3070 Ti:

| | without | with |
| --- | ---: | ---: |
| draws in a frame | 5,783 | 25 |
| `Render` on the CPU | 4.4 ms | 1.4 ms |
| from frame to frame | 8.7 ms | 2.4 ms |
| passes on the GPU, added up | 2.00 ms | 2.03 ms |

The shading itself costs the same or a little more, as each pixel looks its
material up. A scene with few materials gains nothing.

## What the table holds

Solid and cut-out materials of the built-in shader. Glass, surface graphs,
displaced surfaces, hair with its own shadow, impostors, neural pictures and
custom shaders draw as before, and so does a material with a picture that the
renderer draws into, such as a screen. Skinned and morphed meshes, and batches
that `GPUInstances` or meshlet culling already draw on the GPU, are also left
as they are.

Batches join when the materials need the same shader features and move the
same way in the wind. The renderer sorts them side by side.

A new material draws by itself for a few frames, until the table is made
again. That takes about 1.5 ms of CPU time for 4,096 pictures, and it waits
until no material came for four frames, but at most 30. Destroying a picture
that is in the table makes it again in the next frame.

`Renderer.MaterialTable()` says what the table holds and how many draws it
saved. It needs `gfx.FeatureBindlessTextures`, which the Vulkan backend has on
desktop cards. Elsewhere the option does nothing.
