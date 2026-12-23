# Dynamic resolution

A game can lower scene resolution when rendering takes too long and recover
detail when load drops. Output dimensions stay fixed, including the HUD.
The controller is opt-in and uses the renderer's existing 100%, 75% and
50% scales. These are fractions of each dimension. At 50% the scene has
roughly one quarter of the output pixels.

## Use a measured frame budget

Create one controller per renderer on the render thread. For example, this
sets a budget of 16.67 ms.

```go
quality, err := render.NewDynamicResolution(renderer, time.Second/60)
if err != nil {
    return err
}
```

Call `Update` once per measured frame, between draws and **after** any
readback of the finished frame. Use the elapsed GPU work for the whole
frame when available. Supply a positive `time.Duration` from your own
timing source.

```go
changed, err := quality.Update(frameCost)
if err != nil {
    return err
}
if changed {
    log.Printf("Next scene scale %.0f%%", quality.Scale()*100)
}
```

Exclude intentional sleeps, frame pacing and presentation waits. Skip
measurements during pauses, loading or shader warmup. Timing a call that
only queues commands measures CPU submission and can miss GPU load. Frame
intervals can also include simulation or CPU stalls. Reducing resolution
helps most when pixel work dominates. It cannot guarantee a frame rate.

## Policy and recovery

- A manual resolution scale is the ceiling. With automatic settings the
  ceiling follows the preset, including 75% on Low. Changing the manual
  setting to a different value resets the controller's measurements.
- Each new measurement contributes one eighth of the smoothed cost.
  Samples are capped at twice the budget. Eight consecutive smoothed
  readings above 110% of budget drop the scale by one step.
- Raising the scale needs 30 consecutive readings where projected cost at
  the next pixel count is below 95% of budget. After each transition the
  next 30 samples are ignored while new targets settle.
- Changing scale invalidates the old view images. The next draw recreates
  targets. A native post pass that requires the scene depth at presentation
  resolution prevents scaling. Such passes should own their own targets.
- An upscale checks active compute limits against allocated view sizes.
  A rejected change returns an error and preserves existing targets.
  The normal draw checks any new sizes, scene features and allocations.
  If allocation fails on a later draw, skip that timing sample and retry
  after reducing load. See [render pass limits](limits.md).
- To stop adapting, call `quality.Restore()`, check its error and stop
  supplying samples. This restores the preset or explicit ceiling. If the
  device is rebuilt, create a controller for the replacement renderer.

Run `go test -count=1 -run '^TestDynamicResolution' .` from the render
module. Set `GOD3_GFX_BACKEND=vulkan` to run the image test on Vulkan.
The tests supply synthetic frame timings and check actual pixel output
before, during and after scaling. They do not benchmark frame rate.

## Automatic timing in the render loop

Use `render.Config{AdaptiveFrameBudget: time.Second / 60}` when constructing
a renderer directly or through `render.NewPlugin`. Leave the field at zero
for fixed resolution. Give the controller sole ownership of automatic scale
changes. A player can still choose a lower manual ceiling.

Native WGPU writes two timestamps spanning the first through last GPU
pass of one draw submission. A later frame polls the result without
waiting. The renderer starts after eight submitted frames, samples at
most every four frames and keeps one frame sample in flight. Pending shader
compilation, explicit profiling captures, multi-view packets, skipped
or incomplete draws and stale resize results are excluded. Unsupported
devices keep their configured scale. When automatic GI dispatches probes, a second timestamp pair measures
that submission. The controller waits for both intervals, then adds them.
`LastGI` reports probe time and `LastGPU` includes it. Idle probes add
zero. The interval excludes
external compute, simulation, presentation and frame pacing.

Read `renderer.AdaptiveStats()` for the active scale, last valid GPU
interval, sample count, transitions and failures. A timing readback
failure does not resubmit a draw. Verify the asynchronous path with
`GOD3_GFX_BACKEND=vulkan go test -run 'TestAdaptive|TestVulkanAdaptive' .`.
