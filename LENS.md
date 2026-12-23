# Camera effects

Set `gfx.View.Lens` on any camera using the built-in renderer. The zero value leaves the image unchanged. Each view has independent settings and motion history.

```go
view.Lens = gfx.Lens{
    MotionBlur:      0.5,
    MaxMotionPixels: 16,
    MotionStart:     4,
    FocusDistance:   3.2,
    DefocusPixels:   1.5,
    SamplePairs:     4,
    Vignette:        0.18,
    Contrast:        0.12,
    Vibrance:        0.08,
}
```

## Motion blur

The renderer projects opaque scene depth into the previous camera. A shutter fraction of 0.5 covers half a rendered frame of camera travel. The distance covered depends on frame rate. `MaxMotionPixels` caps the full streak in output pixels. It defaults to 20 and stops at 64.

Use `MotionStart` to protect a subject tracked by the camera. For example, a value of 4 keeps the first four units sharp and fades to full motion blur at six. Leave it at zero to include the foreground.

Keep each camera in a consistent view slot. Set `Cut` for one frame after teleporting, loading a shot or changing cameras. A new slot, a changed projection or output size, and re-enabling motion blur each start with an unblurred frame. Still captures need a preceding moving frame to show motion blur.

When the world moves around the camera, set `Origin` each frame to the absolute XYZ coordinates of the local origin. The renderer subtracts those positions in double precision before computing the camera transform. In a world moving forward along negative Z, use `view.Lens.Origin[2] = -distance` when local Z zero lies at absolute Z equal to the negative distance travelled.

A stable `MotionID` adds [object motion](docs/animated-motion.md) to camera motion. Overlapping tracked transparent surfaces contribute an opacity-weighted velocity. Sky rotation contributes motion, while camera translation has no effect on an infinitely distant sky.

## Focus and colour

`FocusDistance` is the positive distance along the camera’s forward axis. Set `DefocusPixels` to the desired radius at infinity. The radius varies with reciprocal depth and is capped at 12 output pixels. Either value at zero disables depth of field.

`Vignette` darkens the corners from 0 to 1. `Contrast` and `Vibrance` accept values from −1 to 1. Positive vibrance favours less saturated colours. The renderer applies these controls after tone mapping and before the HUD.

## Cost

The tone-mapping pass gathers HDR samples for motion and defocus together. It uses existing depth and colour targets, one previous camera per view, and no per-object history. A stationary camera with defocus disabled skips the gather. Subpixel footprints below 0.4 output pixels also skip it. Larger footprints use up to twice `SamplePairs` additional depth and colour samples. The default is four pairs and the maximum is eight. The filter rejects large depth differences to limit colour bleeding and clamps samples inside the active viewport. FXAA fades out where the gather already filters the image. Fog and bloom are evaluated once at the centre of the filter.
