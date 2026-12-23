# Local lights and shadow updates

Set the following fields on a scene light or on a packet's `gfx.Light`.

- Set `Range` to zero to derive the radius where the brightest channel reaches 1% of a unit light.
- A spot light's `Inner` and `Outer` are half-angles in radians. Set a positive outer angle up to π/2 and an inner angle of zero to start the falloff at the axis. With both angles zero the renderer uses 36° and 45°. Spots with an outer half-angle above about 83° (cosine below 0.125) use five overlapping faces aligned with the beam for surface, particle and fog shadows. Reserve five local shadow slots for each such light, or enable virtual shadows to share pages.
- `Profile` specifies four gains from the axis to the edge in cosine space. Values in [0, 1] are quantized to four bits. Zero in all channels disables the profile. This approximates a radial distribution without an IES file.
- `Pattern` uses the low 16 bits as a 4 × 4 spotlight mask in row order from the top left. A set bit transmits light. Zero disables projection. Try 0x3333 to cover one half. Orientation follows the light direction.
- `Volumetric` controls fog illumination. Enable environment fog first. The fog pass ranks beams by scattering strength and distance. Set `Config.VolumetricLights` to choose a budget of 1 to 16 per step. Zero selects 16. Low caps the budget at four. The regular shadow budget is shared with surfaces and fits up to twelve narrow spots, or two point lights. When a regular shadow map is assigned, the beam samples it along the fog ray. Virtual shadow slots are excluded.

Set `Config.PixelLights` or Studio's `pixel_lights` to bound the number of local evaluations per fragment. Zero preserves full cluster shading. This caps work per fragment, without guaranteeing a frame time. Selection gives retained lights a 20% priority bonus to limit changes around ties.

Enable `VirtualSunShadows` to retain four quadrants per sun cascade. Changes invalidate the old and new caster footprints, including bounded wind deformation. Unknown displacement bounds require conservative redraws. Keep contact shadows enabled to supplement blocker-dependent shadow filtering with finite-source screen-space shadows.


## Projected light

For a spot image, use `render.ProjectImage` with a Go image. For an IES Type C fixture, use `render.ParseIES` with the file bytes. It accepts `TILT=NONE` and returns a normalized distribution plus its peak candela. Use that peak as the initial light intensity. Rotationally symmetric, quadrant, half-circle and full-circle profiles are supported.

Pass up to 64 distributions to `render.Config.Projectors` before creating a renderer. On a packet light, set `Projector` to the one-based index. Zero selects ordinary lighting. The raster PBR pass samples the 256 × 256 scalar distribution. The full map is specific to this pass. Keep the simple profile or pattern for other passes where appropriate.
