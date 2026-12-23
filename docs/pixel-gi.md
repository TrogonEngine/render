# Per-pixel indirect light

Set `render.Config.PixelGI`, or call `Renderer.SetPixelGI` between frames, to
trace bounced diffuse light for each pixel. It is off by default, including in
every quality preset. It only runs while ray tracing is on, with portable
compute traversal or native ray queries. `Renderer.PixelGIActive` reports
whether the last frame used it.

The traced light replaces the ambient term from the sky or an irradiance
volume. No probes are needed. Emissive surfaces light their surroundings, and
closed rooms no longer pick up skylight, neither as diffuse light nor in the
environment reflections of rough surfaces.

## How it works

1. Each cell of a half-resolution grid follows one path. At every hit the
   sun and one local light are tested for shadow. The local light is picked
   in proportion to what it would add, out of up to 32 candidates.
2. A path ends where it meets a surface that was visible in the last frame,
   and takes the light accumulated there. Out of view it goes on for up to
   eight segments.
3. Cells accumulate over up to 32 frames. When nearby samples differ from
   the history by more than noise explains, the history is shortened.
4. Four filter passes smooth each cell over its own surface. The result is
   brought to full resolution with its gradient, so normal maps keep their
   detail.

## Cost

Measured on an RTX 3070 Ti at 1920 x 1080 in a simple room with one lamp:

| Traversal | Added frame time |
| --- | --- |
| Native ray queries | 2.1 ms |
| Portable compute | 3.7 ms |

Larger scenes cost more. Memory is about 36 bytes per scene pixel, or 75 MB
at 1920 x 1080. A view whose buffer exceeds the device's storage binding
limit, or whose height times three exceeds the texture limit, keeps the
usual ambient light and logs a warning once.

In that room the converged light is within 2% of the path-traced reference,
averaged over blocks of 8 x 8 pixels. The first frame after a camera cut is
within 14%.

## Limits

- Light settles over several frames. In a bright room about a tenth of the
  old light remains six frames after a lamp goes out.
- Metals count as diffuse where a path meets them, so there are no caustics.
- History follows the camera, not moving objects. Those reuse the light at
  their new place when a surface with the same depth and direction was there.
- Transparent surfaces, particles, plumage and materials with baked
  lightmaps keep their own ambient light.
- Custom shaders that compute ambient light themselves need
  `pixel_indirect` from `pixel_gi_sample.wgsl` to use the traced light.
