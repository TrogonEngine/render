package render

import (
	"fmt"
	"time"

	"github.com/trogonengine/core/contracts/gfx"
)

// The native device writes just two timestamps. poll(true) discards the
// mapping at shutdown, after waiting for the last submission. A nonzero
// submission index indicates success even if the timing itself failed.
type frameTimer interface {
	SubmitFrameTime(*gfx.CommandList) (gfx.SubmissionIndex, func(discard bool) (time.Duration, bool, error), error)
}

// AdaptiveStats describes optional GPU-driven resolution changes. Only
// measurements from complete single-view draws at the current size count.
type AdaptiveStats struct {
	Enabled                    bool
	Samples, Changes, Failures uint64
	LastGPU                    time.Duration
	LastGI                     time.Duration
	Scale                      float32
}

func (r *Renderer) AdaptiveStats() AdaptiveStats {
	var stats AdaptiveStats
	if r.adaptive != nil {
		stats = r.adaptive.stats
	}
	stats.Scale = r.sceneScale()
	return stats
}

type adaptiveQuality struct {
	device        frameTimer
	controller    *DynamicResolution
	stats         AdaptiveStats
	poll          func(bool) (time.Duration, bool, error)
	probes        func(bool) (time.Duration, bool, error)
	probeCost     time.Duration
	gi            bool
	width, height uint32
	scale         float32
	skipped       uint64
	measure       bool
}

func (r *Renderer) startAdaptive() error {
	if r.cfg.AdaptiveFrameBudget < 0 {
		return fmt.Errorf("render: negative adaptive frame budget")
	}
	device, ok := r.dev.(frameTimer)
	// Time probes and the main draw separately on the same queue.
	if !ok || !r.dev.Caps().Features.Has(gfx.FeatureTimestampQuery) || r.sceneScale() > 1 || !r.builtins {
		return nil
	}
	d, err := NewDynamicResolution(r, r.cfg.AdaptiveFrameBudget)
	if err != nil {
		return err
	}
	r.adaptive = &adaptiveQuality{device: device, controller: d, stats: AdaptiveStats{Enabled: true}}
	return nil
}

func (a *adaptiveQuality) fail(r *Renderer, err error) {
	a.stats.Failures++
	if a.stats.Failures == 1 {
		r.log.Warn("render: ignoring failed adaptive resolution sample", "err", err)
	}
}

// Poll outside the frame, after throttling but before any view preparation.
// This allows the controller to discard the previous targets safely. Avoid
// readback stalls and leave manual frame captures entirely in control.
func (a *adaptiveQuality) begin(r *Renderer, p *gfx.FramePacket) {
	a.measure = false
	valid := r.captureProfile == nil && len(p.Views) == 1 && p.Views[0].Width > 0 && p.Views[0].Height > 0 &&
		r.sceneScale() <= 1 && r.cache.pendingCount() == 0
	if a.probes != nil {
		cost, done, err := a.probes(false)
		if !done && err == nil {
			return
		}
		a.probes = nil
		a.probeCost = cost
		if err != nil || cost <= 0 {
			a.probeCost = -1
			if err != nil {
				a.fail(r, err)
			}
		}
	}
	if a.poll != nil {
		cost, ready, err := a.poll(false)
		if !ready && err == nil {
			return
		}
		a.poll = nil
		switch {
		case err != nil:
			a.fail(r, err)
		case valid && a.gi == r.cfg.DynamicGI.Enabled && a.probeCost >= 0 && cost > 0 && a.width == p.Views[0].Width && a.height == p.Views[0].Height && a.scale == r.sceneScale():
			cost += a.probeCost
			changed, err := a.controller.Update(cost)
			if err != nil {
				a.fail(r, err)
			} else {
				a.stats.LastGPU = cost
				a.stats.LastGI = a.probeCost
				a.stats.Samples++
				if changed {
					a.stats.Changes++
				}
			}
		}
	}
	// Leave startup and resize warmup out of the measurements. Sample at
	// most once per four draws with a single readback in flight.
	if valid && r.stats.Frames >= 8 && r.stats.Frames%4 == 0 && len(r.views) > 0 &&
		r.views[0].nativeW == p.Views[0].Width && r.views[0].nativeH == p.Views[0].Height {
		a.width, a.height = p.Views[0].Width, p.Views[0].Height
		a.scale, a.skipped = r.sceneScale(), r.stats.SkippedViews
		a.measure = true
		a.probeCost = 0
		a.gi = r.cfg.DynamicGI.Enabled
	}
}

func (a *adaptiveQuality) submit(r *Renderer) (gfx.SubmissionIndex, error) {
	idx, poll, err := a.device.SubmitFrameTime(&r.cmds)
	if idx == 0 {
		return idx, err
	}
	if err != nil {
		// The frame was already submitted. Never repeat its GPU work.
		a.fail(r, err)
	} else {
		a.poll = poll
	}
	return idx, nil
}

// Idle probes issue no command list and contribute zero. If an interval
// is unavailable, drop the whole sample rather than counting a partial draw.
func (a *adaptiveQuality) submitProbes(r *Renderer, cmd *gfx.CommandList) (gfx.SubmissionIndex, error) {
	idx, poll, err := a.device.SubmitFrameTime(cmd)
	if idx == 0 {
		return idx, err
	}
	if err != nil || poll == nil {
		if err != nil {
			a.fail(r, err)
		}
		a.measure = false
	} else {
		a.probes = poll
	}
	return idx, nil
}
