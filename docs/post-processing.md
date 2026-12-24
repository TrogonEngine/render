# Camera looks and post-process volumes

This page covers exposure, grading and volumes. Colour tables, lens flare, halation, local exposure, hot air and stylised looks are in [camera-looks.md](camera-looks.md).

Run the example in the Render module with Go 1.27.

```sh
CGO_ENABLED=0 go run ./cmd/looks
```

Hold **Right** to travel from a cool box through the neutral centre into a warm sphere. **Left** moves back. **Space** toggles both volumes without moving the camera. To compare all three looks from the same viewpoint, use `go run ./cmd/looks -out /tmp/looks`. The command writes `neutral.png`, `cool.png` and `warm.png`. Set `GOD3_GFX_BACKEND=vulkan` to require Vulkan for the captures.

## Configure a scene

Call [SetPostProcess](../postprocess.go) between frames. Configure the look before prewarming to include the lens variant from the first rendered frame. With a window, pass the output format to `PrewarmBuiltins`.

```go
base := render.PostProcess{Sharpen: .15}
hall := render.PostProcessVolume{
    Center:      mgl32.Vec3{0, 2, 10},
    HalfExtents: mgl32.Vec3{4, 2, 6},
    Weight:      1,
    BlendRadius: 3,
    Priority:    10,
    Look: render.PostProcess{
        Warmth: -.4, ExposureEV: -.25, Sharpen: .15,
        Shadows: mgl32.Vec3{-.2, .05, .35},
    },
}
if err := r.SetPostProcess(base, hall); err != nil {
    return err
}
return r.PrewarmBuiltins()
```

The renderer copies the list. It sorts by increasing priority with input order breaking ties. Each volume supplies a complete look, including zero values. Each camera starts with the base look and blends toward each successive look by that volume's influence. At weight 1 a higher-priority volume fully replaces lower settings in its interior. Zero weight disables a volume. A rejected edit keeps the previous setup. Call `r.SetPostProcess(render.PostProcess{})` to clear everything.

- A box has three positive half extents in world axes. A sphere has a positive `Radius` and zero half extents. Pick one shape.
- Inside the shape, influence equals `Weight`. Outside, it falls smoothly to zero over `BlendRadius` in world units. Zero radius of transition gives a hard edge. Box corners use Euclidean distance.
- `r.PostProcessAt(eye)` returns the interpolated look for a point. The renderer uses the camera position of each view. All pixels in that view share the same look.
- The renderer plugin keeps the settings through device recovery. Use the Studio Camera panel to edit and save a camera and its volume stack.

## Tone curve

`render.Config.ToneCurve` maps scene light to the display. It applies to every view. Change it between frames with `r.SetToneCurve`.

| Curve | Result |
| --- | --- |
| `render.ToneACES` | The default. Strong contrast, but very bright saturated colours can shift hue because each channel is compressed alone |
| `render.ToneAgX` | Softer contrast. Bright saturated colours fade towards white. Midtones are darker than with ACES, so raise the exposure or contrast to taste |

Compare the two with `go run ./cmd/looks -tone agx -out captures`.

## Controls and rendering order

| Control | Range | Result |
| --- | --- | --- |
| ExposureEV | −8 to 8 | Adds stops before the filmic curve, on top of player exposure, the scene and automatic exposure |
| Warmth and Tint | −1 to 1 | Blue to amber, green to magenta |
| Shadows, Midtones, Highlights | −1 to 1 per RGB channel | Gain offsets blended by display-linear luminance |
| Contrast | −1 to 1 | Smooth curve around 0.5 with black and white anchored |
| Saturation | −1 to 1 | Monochrome at −1, original at 0, twice the colour difference at 1 |
| Sharpen | 0 to 1 | Four extra samples with a bounded detail term |
| Aberration | 0 to 12 | Two extra samples to shift red and blue radially, measured in native output pixels at the corners |

The [shader](../shaders/grade.wgsl) runs in the existing tone mapper, after the tone curve and optional FXAA. It applies edge enhancement, radial separation, colour gains, contrast and saturation before grain and HUD composition. Extra taps clamp to the active viewport when the [scene scale changes](dynamic-resolution.md). The filter requires no new render targets. The shared frame uniform grows by 64 bytes. A zero look retains the original sampling path.

## Verify

```sh
go test -count=1 -run '^Test(PostProcess.*|DeviceLossRecovery)$' .
GOD3_GFX_BACKEND=vulkan go test -count=1 -run '^Test(PostProcessImage|PostProcessEdges|DynamicResolutionImage)$' .
```

These checks cover overlapping regions and priority, invalid parameters, independent views, prewarming, device loss, monochrome conversion, exposure, scaled edges, and byte-for-byte restoration after disabling the look.

## Studio camera

Choose **Camera** in the Studio footer. The left column edits spherical
or box volumes, priority, weight, blend distance, exposure and warmth. The
map shows the boundaries and transition regions around the camera. Use the
arrow keys to move through the volumes. The right column edits the film
gate, lens, aperture, shutter, ISO, focus, meter, distortion, glare and
17-point RGB curves. Tracking the red subject is a preview option.
Save writes `camera.json` at the project root.

Load the file with `render.LoadCamera`. Apply its Base and Volumes through
`SetPostProcess`, set the view transform and dimensions, then call
`file.Camera.Apply(&view, fps, target)`. Pass a world position for tracked
focus or nil for manual distance. The film gate and lens use mm, focus
uses metres and shutter uses seconds. Exposure is relative to f/2.8,
1/48 second and ISO 100. The camera uses reverse Z.

Set `FilmCamera.Iris` before calling `Apply` to control blade shape and
anamorphic bokeh. The [aperture and spectral tracing guide](high-end-rendering.md#aperture-and-spectral-tracing)
shows how to use the same lens for an offscreen reference frame.

## Linear scRGB

Set `window.Config.ScRGB` to require a Vulkan RGBA16F swapchain with
extended linear sRGB. A surface without that color space fails startup.
Use `render.Config.Display` to set paper white, peak and UI in nits.
The default levels are 203, 1000 and 160. A linear scRGB value of 1
represents 80 nits. Select the peak for the actual target display.

```sh
CGO_ENABLED=0 go run ./cmd/looks -scrgb -white 200 -peak 800 -ui 120 -duration 4s
```

Use an offscreen RGBA16F view and `ReadLinearView` to read float values.
`ReadView` converts a float view to SDR relative to paper white, clipping
highlights. To preserve the SDR filmic shoulder, add an ordinary 8-bit
offscreen view alongside the HDR surface. TestVulkanSurfaceLevels checks
the two views and the independent UI level on a GPU texture. The window
command above checks the negotiated format and submitted surface frames.

For a 10-bit PQ target, follow the [HDR10 output guide](high-end-rendering.md#hdr10-output).
Both display modes use the same paper white, peak and UI settings.
