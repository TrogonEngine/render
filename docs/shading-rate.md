# Shading rates

On a device with `gfx.FeatureVariableRateShading` the material of a surface can run once for a block of up to 4x4 pixels. Coverage and depth keep the full resolution, so outlines stay sharp. Today that is Vulkan with `VK_KHR_fragment_shading_rate`. Elsewhere the options below change nothing.

## By contrast and motion

```go
render.Config{AdaptiveShading: render.DefaultAdaptiveShading}
```

or `Renderer.SetAdaptiveShading` between frames. Before the opaque pass, a small pass picks a rate for each tile of 16x16 pixels. It looks at the last frame, moved to where the camera is now. A tile gets coarser where the error stays below what the eye notices at that brightness, and motion raises that limit. The method is from Yang and others, "Visually Lossless Content and Motion Adaptive Shading in Games", 2019.

A coarse tile shows less detail than there is. So each tile is shaded in full in every eighth frame, and only gets coarser right after that. It may get finer at any time.

The number is the error that may go unseen. In the gallery of `cmd/devicefeatures` (14 area lights, ten with shadows, the camera walks and turns, 1920x1080, RTX 3070 Ti, no anti-aliasing):

| Threshold | Runs of the material | Opaque pass | GPU frame | PSNR |
| --- | --- | --- | --- | --- |
| 0 (off) | 100 % | 3.83 ms | 4.23 ms | |
| 0.01 (default) | 33 % | 1.74 ms | 2.23 ms | 51.1 dB |
| 0.02 | 29 % | 1.61 ms | 2.09 ms | 48.0 dB |
| 0.035 | 25 % | 1.52 ms | 2.00 ms | 44.3 dB |
| 0.07 | 21 % | 1.36 ms | 1.85 ms | 41.1 dB |

The pass that picks the rates takes 0.07 ms. From 0.02 on, blocks show in soft highlights when you look closely. The option helps where materials and lights are the cost, and does nothing for a scene of many small triangles. It is off by default because it changes the picture.

Limits:

- Only the opaque pass has rates. Traced light and the scene behind a portal keep the full rate.
- Alpha masks, fading objects and materials whose shader discards keep the full rate too.
- The motion is that of the camera. An object that moves by itself is judged as if it stood still, which is on the safe side.
- With 4x anti-aliasing the device may refuse the largest blocks and use smaller ones.

## By material

`MaterialDesc.ShadingRate` sets the rate wherever the material shows, without looking at the picture. Use it for large smooth surfaces. It works with or without the option above, and the coarser of the two counts.
