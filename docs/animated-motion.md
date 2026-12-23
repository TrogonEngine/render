# Animated motion vectors

Enable `render.AATemporal` or `render.AATemporal4x` and give each moving
opaque, alpha-masked or blended part a stable, unique `gfx.Instance.MotionID`.
Submit the current transform, palette and morph range as usual. The renderer
retains its own copy of the last submitted pose. Packet order and palette
offsets can change every frame.

Scene morphs and posed character parts use `TrackEntityMotion` to
derive the ID from the entity UUID and submesh, including rest frames.
Explicit IDs take precedence. Use IDs below 2⁶³ for manually tracked parts
to keep the two namespaces separate.

For a character with several submeshes, keep a separate ID for each visible
part. The parts can share a joint palette. To teleport an object, give its
parts fresh IDs. Set `view.Lens.Cut` for one frame when switching cameras.

The velocity pass applies each frame's morph weights before skinning. It
also handles a return to the base shape when the new weight count is zero.
Changing mesh, submesh or level of detail invalidates that part's previous
position. An incomplete or failed render discards pose history.

Set `view.Lens.MotionBlur` above zero to use these velocities for shutter
blur, including when the camera is stationary. The lens reads one scene-resolution
RGBA16F velocity texture. At overlaps it uses an opacity-weighted average
of valid displacements and the visible pane’s depth tag. The shutter uses the
existing sample and pixel limits. With temporal AA disabled, the lens uses
camera motion alone.

The first tracked skin or morph in a frame requires storage for the
previous and current joint or active-weight streams. Fixed-topology GPU
deformation streams save 12 bytes per vertex on the GPU after all views
finish drawing. Multiple instances share the snapshot. A stream updated
several times between frames uses its last submitted positions. Unchanged
streams skip the capture dispatch.

Give a built-in alpha billboard a stable `gfx.Billboard.MotionID`. The
Effects system supplies these IDs automatically. They are separate from
instance IDs. A reused emitter ID with a decreasing age, or two particles
sharing an ID in a frame, invalidates the previous position. Additive and
custom particle shaders have no tracked motion.

### Transparent layers

Built-in temporal AA keeps the opaque scene and **up to four ordered
transparent layers** in separate histories. Give each blended PBR mesh,
glass pane, surface graph or built-in alpha billboard a stable motion ID.
A tracked fragment behind opaque depth or below 25% opacity leaves the
underlying velocity alone. Untagged objects and arbitrary vertex shaders
have no object velocity.

The renderer starts with a snapshot of the opaque scene. In each eye’s
back-to-front draw order, a tracked mesh starts a new layer when another
tracked surface precedes it. Billboards follow that same order, even when
a single particle run crosses several panes. Panes may share a material
and an instance batch.

With five or more layers, the three nearest mesh boundaries stay separate
and all remaining draws share the rear history. For example, six panes
produce three individual histories in front of one group containing the
three farthest panes. All six still contribute colour. Each group stores
the motion and depth of its last covered fragment and sums optical depth
to find its transmittance. This follows draw order, so intersecting
geometry can still share a history. Particle-only scenes, indirect draws
without individually ordered meshes and order-independent optical
mixtures use one group over the opaque scene.

The renderer grades each capture with the scene lens and subtracts the
transmitted background from the graded colour above it. This signed
contribution includes refraction and the effect of the tone curve.
Each layer reprojects its own samples, rejects mismatched depths before
interpolation and limits history colour to its current neighbourhood.
A single draw composites all layers over the independently filtered
opaque image. External upscalers receive the combined velocity and
handle their own histories.

Removing the last pane exposes the opaque history. A camera cut, resize
or failed frame resets history. Changing the number of groups reseeds
the transparent histories. If two panes swap their sorted positions, each
changed slot starts from the current colour.

The first tracked transparent draw allocates four scene-resolution and
four output-resolution RGBA16F targets per view in addition to the normal
velocity and history. Each further group adds three scene-resolution and
two output-resolution targets as needed. The renderer reuses the current
history destinations for grading before writing their final colours.
Opaque-only views allocate none of these extra targets.

Run `go test -run '^TestTemporalTransparent' -v .` in the renderer
directory. The tests read back four independent motion vectors, depth
tags and signed colour contributions. They also cover six-pane overflow,
mixed particles, partial occlusion, camera cuts, half resolution and
four-sample MSAA on a native GPU.

### Wind

Tagged parts with wind bending use each view’s previous wind velocity,
gust, time, origin and local tunnels. A change to the material’s bending
parameters invalidates the old pose. The first frame after a camera cut
starts new wind history.

### Texture detail during camera motion

At native resolution, reprojecting history by a fraction of a pixel on
every frame can blur lettering and paving during a camera pan. For a
fractional offset `f`, bilinear sampling adds variance `f * (1 - f)` on
that axis. The resolve estimates the lost contrast from the four axial
neighbours already read for colour clipping. It weights the horizontal
and vertical corrections separately, so a horizontal pan leaves vertical
detail alone. Whole-pixel shifts need no correction.

The correction applies only to camera motion on surfaces with consistent
history depth. It skips sky, tracked motion, silhouettes with their own
filter and temporal upscaling. The resolve clips corrected colour to the
current neighbourhood and uses the original history for lighting-change
detection. This adds no texture reads, passes or history buffers.

Run `go test ./render -run '^TestTemporalPan' -v` from the workspace.
The stripe test measures coverage and its change as the camera reverses
direction at four speeds. A second test compares a panning diagonal
texture with the expected brightness and contrast of its cosine pattern.

### Thin moving edges

At native resolution, temporal AA follows the foreground velocity on both
sides of a moving silhouette. This keeps a blade of grass or a wire from
growing thicker when the projection jitter alternates between foreground
and background. The resolve searches the four adjacent depth samples. If
the centre and all four neighbours show sky, it checks the diagonals for
a moving silhouette that only crosses a corner. On a tracked foreground
with no depth break, it also checks the diagonals for a narrow gap. The
foreground keeps its own velocity in that case.

At a depth break, history from either visible layer can contribute. The
four inner samples use the positive part of a cubic filter. On a moving
edge with reliable history, eight outer samples restore contrast before
the resolve clips the result to the current colour neighbourhood. The
weights vary continuously across half-pixel boundaries. As a silhouette
starts moving, the current-frame filter fades from quadratic to linear
weights to suppress bright ringing. Stationary textures retain the
quadratic filter.

Where several thin silhouettes overlap, the previous pixel may contain
coverage from a third depth. On a tracked edge moving up to 0.15 pixels
per frame, the resolve includes those samples in the coverage estimate.
Their contribution fades to zero at 0.5 pixels per frame. The current
neighbourhood still limits the resulting colour.

The foreground needs a valid motion vector and opaque or masked coverage.
The extra filter only tracks displacements up to two pixels per frame.
Faster motion, blended layers and temporal upscaling use the usual
per-surface reprojection. No additional history texture is allocated.
Run `go test ./render -run 'TestTemporal(MovingSilhouettes|DiagonalCoverage|Canopy)' -v`
from the workspace. The tests measure coverage, integrated brightness and
trailing pixels as the blades reverse direction. The diagonal test also
compares frame-to-frame changes against the projected area of each blade.
The canopy test counts abrupt changes where two layers cross against a
bright sky and checks that the leaves retain their area and contrast.

### Temporal upscaling

With temporal AA active, setting the scene resolution scale to 0.5 or
0.75 enables reconstruction from jittered input pixels. The first frame
after a scale change or camera cut starts with spatial filtering. Later
frames weight observations by distance to the source texel center and
reject mismatched depth. Motion and depth sample the same raster position.
HUD compositing occurs at output resolution after reconstruction. An
explicit FSR 1 selection retains its own spatial upscaling path.

## Optional GPU providers

Call `Renderer.SetTemporalAdapter` between frames with a matching backend,
an optional PCI vendor ID and the required feature mask. The renderer
requires temporal AA on a physical GPU. An explicit FSR 1 selection is
incompatible. A nil provider restores built-in processing. Changing the
provider invalidates temporal history.

The [dispatch contract](../adapter.go) borrows per-view inputs only for
the callback. Upscale receives the internal scene, reverse-Z depth, HDR,
camera reprojection, jitter and optional motion vectors. The prior result
is invalid when Reset is set. Write a native-size display-linear RGBA16F
attachment with square root of reverse-Z in alpha. Generate runs on request
through InterpolateView with two resolved frames and writes a pre-HUD sRGB
midpoint to RGBA8Unorm. It requires a valid pair and skips camera cuts.
Encode all passes in the supplied list, specify the output viewport and
leave submission to the renderer. The application owns provider pipelines.

[TestPlatformDelivery](../delivery_test.go) exercises both callbacks using
the engine's own shaders. [TestFidelityFXNative](../fidelity_test.go)
runs the optional AMD implementation.

## AMD FSR 3 on Vulkan

On Linux x86-64, build the optional provider separately using CMake, a C++20
compiler and Vulkan development libraries. The [pinned Vulkan
port](https://github.com/FireBurn/UniversalScalers-Vulkan/tree/35cc0a591a5d828b374d198f2c12801883043bed)
supplies the FidelityFX 3.1.6 upscaler, optical flow and interpolation.
The Go engine loads the shared library only on request. No third-party
runtime is bundled. See the port's [notices](https://github.com/FireBurn/UniversalScalers-Vulkan/blob/35cc0a591a5d828b374d198f2c12801883043bed/NOTICE.md)
before redistributing a build.

Run from the renderer directory with a clean checkout of that revision.

```sh
git clone https://github.com/FireBurn/UniversalScalers-Vulkan.git /tmp/usvk
git -C /tmp/usvk checkout --detach 35cc0a591a5d828b374d198f2c12801883043bed
tools/fsr3/build.sh /tmp/usvk /tmp/fsr3-build
tools/fsr3/verify.sh /tmp/fsr3-build/libtrogon_fsr3.so both
```

Verification needs Vulkan tools and the Khronos validation layer. Select
a physical device with `VK_DRIVER_FILES` when multiple drivers are installed.
Use `upscale` in place of `both` on devices lacking unformatted storage reads.

Create the renderer with `AATemporal`, no FSR 1 and a scene scale of 0.5,
0.75 or 1. Pass an absolute path to a trusted local build. Loading a
provider executes native code in the process. Never use a path from a scene.
The second argument enables frame generation.

```go
if err := r.SetFSR3("/tmp/fsr3-build/libtrogon_fsr3.so", true); err != nil {
    return err
}
```

- Supply an SDR view with `gfx.PerspectiveReverseZ`, stable motion IDs
  and frame duration in seconds in `FramePacket.Elapsed`. Mark cuts with
  `View.Lens.Cut`. Each view has its own history. Resizing starts a new pair.
- `gfx.FeatureNativeStorage` is required for upscaling. Interpolation
  additionally requires `gfx.FeatureNativeStorageRead`. Unsupported requests
  return an error. No CPU rendering or alternate scaler is selected.
- The [provider](../fidelity.go) records directly into the renderer's Vulkan
  command buffer. It converts depth, velocity and pre-HUD color on the GPU.
  The [bridge](../tools/fsr3/provider.cpp) keeps image views alive until
  outstanding submissions finish. SDK-private allocations are outside the
  renderer's texture counters.
- When enabled, interpolation runs on every rendered frame to maintain
  optical flow. Use `r.InterpolateView(i)` after a successful draw to obtain
  the midpoint if available. The application schedules it before the newest
  frame and adds the HUD separately. Automatic presentation pacing is outside
  this adapter. Call `r.SetTemporalAdapter(nil)` between frames to detach.
