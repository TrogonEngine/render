# Material graph

Open [index.html](index.html) directly in a desktop browser. The editor runs
locally without a server. It keeps the latest graph in browser storage when
available. **Save graph** downloads an editable JSON file. Reopen that file
with **Open**. Use **Undo** to recover a graph after loading or resetting it.

Drag a node by its header. Click an output, then an input of the same
colour. Click an occupied input to disconnect it. Green sockets carry linear
RGB and violet sockets carry numbers. Swatches enter as sRGB. Mix and
Multiply operate on the linear values. The canvas previews a sphere under an
adjustable lamp using approximate shading. Check the final lighting,
transparency order and refraction in the engine.

## PBR material

Connect numbers to roughness, metallic, clearcoat or opacity. Connect a
colour to scattering to control how much light wraps around a surface per
channel. Turn on **Glass** for a refractive material and set its index
between 1 and 3. Glass or opacity below 1 selects alpha blending.

**Export .material** evaluates constant expressions and downloads a schema 1
PBR source file for the asset baker. Put it in the project's assets directory
and bake normally. This export does not include texture references or
per-pixel UV functions.

## Unlit WGSL

Switch to **Unlit WGSL**, add **UV checker** and connect its number output to
the **Weight** of **Mix colours**. The preview should show the two colours
alternating. **Export WGSL** writes a rigid mesh shader that uses Trogon's
built-in vertex include, instance colour, emission and opacity. Only those
unlit inputs affect the output. Register the source before creating a
material.

```go
if err := r.RegisterShader(r.MaterialProgram("lagoon", string(source))); err != nil {
    return err
}
id, err := r.CreateMaterial(&gfx.MaterialDesc{Shader: "lagoon"})
```

Set `Alpha: gfx.AlphaBlend` in the descriptor for translucent output.
Use the renderer's include processor when loading the source. Raw WGSL
compilers cannot resolve the engine include by themselves.

Run `node --test graph.test.js` in this directory to check graph validation,
linear mixing, PBR output and procedural WGSL generation.
