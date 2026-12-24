# Local lights and shadow updates

Set the following fields on a scene light or on a packet's `gfx.Light`.

- Set `Range` to zero to derive the radius where the brightest channel reaches 1% of a unit light.
- A spot light's `Inner` and `Outer` are half-angles in radians. Set a positive outer angle up to π/2 and an inner angle of zero to start the falloff at the axis. With both angles zero the renderer uses 36° and 45°. Spots with an outer half-angle above about 83° (cosine below 0.125) use five overlapping faces aligned with the beam for surface, particle and fog shadows. Reserve five local shadow slots for each such light, or enable virtual shadows to share pages.
- `Profile` specifies four gains from the axis to the edge in cosine space. Values in [0, 1] are quantized to four bits. Zero in all channels disables the profile. This approximates a radial distribution without an IES file.
- `Pattern` uses the low 16 bits as a 4 × 4 spotlight mask in row order from the top left. A set bit transmits light. Zero disables projection. Try 0x3333 to cover one half. Orientation follows the light direction.
- `Volumetric` controls fog illumination. Enable environment fog first. The fog pass ranks beams by scattering strength and distance. Set `Config.VolumetricLights` to choose a budget of 1 to 16 per step. Zero selects 16. Low caps the budget at four. The regular shadow budget is shared with surfaces and fits up to twelve narrow spots, or two point lights. When a regular shadow map is assigned, the beam samples it along the fog ray. Virtual shadow slots are excluded.

Set `Config.PixelLights` or Studio's `pixel_lights` to bound the number of local evaluations per fragment. Zero preserves full cluster shading. This caps work per fragment, without guaranteeing a frame time. Selection gives retained lights a 20% priority bonus to limit changes around ties.

Enable `VirtualSunShadows` to retain four quadrants per sun cascade. Changes invalidate the old and new caster footprints, including bounded wind deformation. Unknown displacement bounds require conservative redraws. Keep contact shadows enabled to supplement blocker-dependent shadow filtering with finite-source screen-space shadows.

## Colour temperature

Set `temperature` on a scene light or sun to tint its colour by a lamp's colour temperature in kelvin: 1900 for a candle, 2700 for a warm bulb, 4000 for an office tube, 6500 for daylight. Zero leaves the colour alone. The tint has a luminance of 1, so a light keeps its brightness as you warm it. In a packet, multiply the light's `Color` by `gfx.KelvinRGB`.

## Tube lights

A tube light (`gfx.LightTube`, `type: tube` on a scene light) is a glowing capsule: a neon sign, a strip lamp, a sabre. `Width` is its length, along the light's local X, and `Height` is its thickness. `Intensity` is what it sends straight out from its side, so the same tube made longer is not brighter far away. It lights all around, stretches its highlight along its length, and casts shadows from its centre with six faces, as soft as its outline is large. Something close to a long tube therefore has a shadow a little too hard along it.

Reflections and both kinds of probe light take tubes. Water and decals see a two-sided rectangle of the same size, which has no light at its thin edge. Fog takes tubes with `Volumetric` set, but leaves the other area lights out. Draw the glowing tube itself as an emissive mesh.

## Light channels

Light channels say which lights reach which objects: a hero light that leaves the set alone, or a menu character lit apart from its room. There are eight, one per bit, in `Channels` on `gfx.Instance`, `gfx.Light` and the sun, and in `channels` on their scene components. A light reaches an object when they share a channel. Zero, the default, is every channel.

An object outside a light's channels also casts none of its shadows. Reflections, per-pixel indirect light and the reference tracer light what their rays hit by the same rule. These ignore channels: ray-traced shadows (an object still blocks them), dynamic light probes, contact shadows, fog, water, particles and decals, which every light reaches.

The first frame with a channel, a tube, a colour picture or a moon builds a second variant of the materials and ray programs in use, in the background. Until it is ready, every light reaches everything and a tube shines as a two-sided rectangle. Other scenes pay nothing. A shadow map that leaves objects out is culled on the CPU.

## A second sun or a moon

`FramePacket.Moon` is a second directional light. In a scene it is another `gfx.sun` with `moon` set. It has its own colour, temperature, channels, disc size and shadow maps. Each view's shadow slices are shared with the sun, so when both cast shadows the sun's `ShadowDistance` holds for both, and `Ambient` always comes from the sun.

Its shadow maps are extra layers of the shadow atlas, one per cascade: 64 MiB with four at 2048 texels. The atlas grows the first time a scene has a moon with shadows, which rebuilds the views once. Turn those shadows on while loading, not in the middle of a shot. A device that cannot hold the layers logs a warning and lights without them.

Surfaces, lit particles, water glitter, reflections and both kinds of indirect light take the moon. It lights clouds and volumetric fog as the sun does, with its shadows. It does not draw a disc in an authored sky or cast contact shadows. Its shadows are always maps, also when the sun's are ray traced. Room probes leave out a moon that casts shadows, as they capture no map for it.

## Capsule shadows

A character in the shade has no shadow map to ground it, and screen-space ambient occlusion is too short to do so. `FramePacket.Capsules` are invisible capsules that take ambient light from the surfaces near them: where they touch, and, with `Light` set, in a soft shadow away from where most of the ambient light comes from. The length of `Light` is the share of the ambient light that comes from there; `Angle` sets how soft its shadow is. They need no shadow map and no ambient occlusion setting.

`gfx.FitCapsules` makes a capsule for each joint of a skinned mesh while loading, and `FramePacket.AddCapsules` places them with the instance's palette and transform. In a scene, add `gfx.capsule_shadow` beside the `gfx.mesh_instance`. A rigid mesh gets one capsule.

A pass after ambient occlusion draws a box per capsule and multiplies the closed-form answer into the occlusion image, so it adds no noise and nothing to the material shaders. It took 0.55 ms at 1920x1080 on an RTX 3070 Ti for three characters of twelve capsules close to the camera, and less further away. A packet draws up to 1024 capsules; `RenderStats.Capsules` counts the ones left out.

Capsules darken ambient light only, not lamps or the sun, and not water or particles. With ray tracing on, the contact part is left to the traced occlusion; with per-pixel indirect light they are off, as the traced light already sees the character. Palettes that the GPU animates have no joints on the CPU to place capsules with.

## Projected light

For a spot image, use `render.ProjectImage` with a Go image. For an IES Type C fixture, use `render.ParseIES` with the file bytes. It accepts `TILT=NONE` and returns a normalized distribution plus its peak candela. Use that peak as the initial light intensity. Rotationally symmetric, quadrant, half-circle and full-circle profiles are supported.

Pass up to 64 distributions to `render.Config.Projectors` before creating a renderer. On a packet light, set `Projector` to the one-based index. Zero selects ordinary lighting. The raster PBR pass samples the 256 × 256 scalar distribution. The full map is specific to this pass. Keep the simple profile or pattern for other passes where appropriate.

## Colour pictures and screens

A light can also send out a colour picture, still or moving: a slide, a stained-glass window, a television. Give the pictures to `render.Config.LightImages` and set `Image` on the light, counted from one. Spots throw it over their cone, upright. Point lights throw it all around as a panorama whose bottom edge is where the light points. Rectangles and discs show it on their face, so a screen lights the floor in front of it with the colours of its nearest part, and a polished floor mirrors the picture. A spot's or point light's scalar `Projector` multiplies its picture. Tubes ignore it.

`render.NewLightImage` cuts an image into the frames of a flipbook and converts them to linear light. A frame is a square of 16 to 256 texels, stretched over the light. `FPS` plays it in a loop and `Smooth` fades between frames; `Renderer.ShowLightImage` sets the frame by hand. For a video or a live screen, replace a frame with `Renderer.UpdateLightImage`, which filters it on the CPU. The pictures may be brighter than one, so that a sun on a screen glows. They take 4 bytes a texel and a third more for the blurred levels, 64 MiB at most.

On a screen, the light's colour comes from one blurred look at the picture, as in Heitz's method for textured polygonal lights. It follows smooth pictures closely. Next to a hard edge between two strong colours it mixes them a little too much.

Surfaces, lit particles and volumetric fog show the picture. Reflections, dynamic light probes, water and decals get its average colour. The glowing screen itself is an ordinary emissive mesh with the same picture.

`go run ./cmd/lights -out captures` draws every kind of light on this page next to the same scene without it.

## Sampling lights in mirrors

Enable `Config.RayReservoirs` when creating the renderer and set `packet.Environment.RayTracing = true`. With more than eight local lights, the first visible reflected hit samples eight candidates. A weighted reservoir selects one light to test for visibility and scales its contribution by the estimated sampling weight. Short lists and later specular hits use the full list. The offline reference integrator continues to evaluate all lights.

Temporal AA adds the previous frame's reprojected reservoir and two neighbouring reservoirs. The shader checks receiver depth, reflected instance index, normal and light count. A camera cut or a viewport change clears reuse. Renderers with changing light lists should signal cuts on large lighting changes. Sampling can miss small bright lights, especially on the first frame.

The resolve uses a 5 × 5 neighbourhood on the half-resolution grid. Depth, surface normals and reflection coverage reject unrelated samples. Local luminance variance controls smoothing and clipping of isolated bright samples. Each pair of history banks adds 32 bytes per trace cell, about 15.8 MiB at 1920 × 1080 before bucket rounding. Leave the option off to use the original allocation and direct light loop.

## Light traced per pixel

[Traced lighting](path-tracing.md) replaces shadow maps and light lists with
rays, for direct light or for the whole picture. [Caustics](caustics.md) adds
the light that glass and polished metal focus.
