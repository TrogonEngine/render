# Local lights and shadow updates

Set the following fields on a scene light or on a packet's `gfx.Light`.

- `Profile` specifies four gains from the axis to the edge in cosine space. Values in [0, 1] are quantized to four bits. Zero in all channels disables the profile. This approximates a radial distribution without an IES file.
- `Pattern` uses the low 16 bits as a 4 × 4 spotlight mask in row order from the top left. A set bit transmits light. Zero disables projection. Try 0x3333 to cover one half. Orientation follows the light direction.
- `Volumetric` controls fog illumination. Enable environment fog first. The fog pass uses up to four unshadowed local beams.

Set `Config.PixelLights` or Studio's `pixel_lights` to bound the number of local evaluations per fragment. Zero preserves full cluster shading. This caps work per fragment, without guaranteeing a frame time. Selection gives retained lights a 20% priority bonus to limit changes around ties.

Enable `VirtualSunShadows` to retain four quadrants per sun cascade. Changes invalidate the old and new caster footprints, including bounded wind deformation. Unknown displacement bounds require conservative redraws. Keep contact shadows enabled to supplement blocker-dependent shadow filtering with finite-source screen-space shadows.
