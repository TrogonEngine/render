# Virtual textures

Run the headless example from the render module.

```sh
go run ./virtualtexture/cmd/tiles -out /tmp/tiles
go run ./virtualtexture/cmd/tiles -lit -out /tmp/tiles-lit
go test ./virtualtexture/...
```

The first four frames show nine pages of a 16,384 × 16,384 image streaming into
a 264 × 264 atlas. The blue placeholder comes from the coarsest tile.
The shader uses the same mesh, texture IDs and material for all frames.
With `-lit`, the last two frames turn the sun away from the surface
and switch on a green point light. Both use the fully resident pages.

## Using the cache

1. Call `virtualtexture.Register(r)` once per renderer. Create a cache with
   `New(Config{Tile:64, Pages:256, Side:4, Read:source})`. The virtual
   image spans `Pages * Tile` texels on each axis. Level zero has
   `Pages × Pages` tiles, halved at each mip down to a single pinned tile.
   Read the requested page from storage or generate it on demand. Fill the
   one-texel border from adjacent texels of the same mip for bilinear filtering.
2. Call `binding, err := cache.Bind(r)` and assign `binding.Material()`
   to a rigid instance with UVs in [0,1]. The shader clamps UVs and multiplies
   sRGB texture samples in linear space by the instance tint.
3. Before each frame, call `stats, err := cache.Update(rect, mip, budget)`.
   Supply a nonempty rectangle in level-zero texels, a desired mip and
   the maximum number of synchronous tile reads. For disjoint regions use
   `cache.UpdateRegions(rects, mip, budget)` with a nonempty slice of
   rectangles. Overlapping tiles count once against the shared budget.
   The cache raises the mip
   if needed to fit all visible tiles in `Side² - 1` slots. It protects
   visible tiles before evicting the least recently requested pages.
   `Pending` counts missing pages at the selected mip. The table directs
   missing lookups to the closest resident ancestor.
4. Call `binding.Sync()` before rendering. Handle errors before drawing.
   Close the binding before closing the renderer.

## Lit surfaces

Use `BindPBR` in place of `Bind` for an opaque, lit material. The fragment
shader resolves the virtual base colour before running the built-in PBR
lighting, including sky and probe reflections, sun and local lights,
diffuse irradiance, ambient occlusion and shadows.

```go
binding, err := cache.BindPBR(r, gfx.MaterialDesc{
    Params: gfx.MaterialParams{
        BaseColor: mgl32.Vec4{1, 1, 1, 1}, // white keeps the source colours
        Roughness: .7,
        Metallic: .1,
    },
})
if err != nil {
    return err
}
instance.Material = binding.Material()
```

Leave the shader, feature list and base colour and metallic-roughness
texture handles unset. The binding reserves those two slots for the sRGB
atlas and linear page table. Metallic and roughness come from the material
parameters multiplied by the source maps. Use
`FromMaterial(base, normal, metallicRoughness, tile, side, repeat)` for
linear detail maps that share the base dimensions and UVs. Either map can
be nil. With detail enabled, leave the normal handle unset. A second
linear atlas stores normal XY, roughness G and metallic B together,
adding `4 × (Side × (Tile + 2))²` bytes per copy. Both atlases share
the page table. Keep independently bound maps such as occlusion and
emission alive until the binding closes.
For static batches, add `virtualtexture.Shader` to `render.Config.RigidShaders`
before creating the renderer.

## Costs and limits

Atlas and table together occupy
`4 × ((Side × (Tile + 2))² + Pages²)` bytes on each of CPU and GPU.
The CPU also holds one staging tile and the residency map. Pages must be
a power of two up to 4096, Tile between 1 and 2048, Side between 2 and
256 and the physical atlas at most 8192 texels on each axis.

Visibility and the desired mip come from the caller. Both opaque variants
use one requested mip per cache. Each binding publishes changed atlas
slots before the linear RGBA8 indirection table. A 128-pixel tile
transfers 67,600 bytes per atlas, including the filter border.

At mip zero a new page changes one four-byte table cell. Evicting an
unrelated fine page changes a second cell. Adjacent edits can share a
write. Bindings track their last successful publication independently.
A table snapshot covers changes spanning at least half the table, more
than 16 separate writes, or more than 64 edits since the last sync.
Devices without rectangular writes receive full changed textures.
Unchanged frames skip writes.

The scene plugin uses the previous depth pyramid on Vulkan, DirectX 12
and Metal to filter blocks of 64 triangles. It clips partially visible
triangles on the CPU, keeps separate requests across blocks, cameras and
placements, and splits UV intervals at wrap seams. Frustum expansion
accounts for wind, skinning and morph weights. The scene plugin uses
the same [pose bounds](../docs/world-stream.md) as geometry streaming.
A positive `scenerender.Config.MotionRadius` overrides the estimate.
If displacement is unknown, the plugin requests the full texture.
