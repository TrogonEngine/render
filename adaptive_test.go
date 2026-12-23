package render

import (
	"errors"
	"os"
	"testing"
	"time"

	"github.com/trogonengine/core/contracts/gfx"
	"github.com/trogonengine/render/null"
)

type delayedFrameTimer struct {
	*null.Device
	duration        time.Duration
	fail, busy      bool
	calls, discards int
}

func (d *delayedFrameTimer) SubmitFrameTime(l *gfx.CommandList) (gfx.SubmissionIndex, func(bool) (time.Duration, bool, error), error) {
	idx, err := d.Device.Submit(l)
	d.calls++
	if err != nil {
		return idx, nil, err
	}
	if d.fail {
		return idx, nil, errors.New("timing unavailable")
	}
	if d.busy {
		panic("two concurrent timing reads")
	}
	d.busy = true
	delay := true
	sample := d.duration
	return idx, func(discard bool) (time.Duration, bool, error) {
		if delay && !discard {
			delay = false
			return 0, false, nil
		}
		d.busy = false
		if discard {
			d.discards++
		}
		return sample, true, nil
	}, nil
}

func TestAdaptiveFrameBudget(t *testing.T) {
	d := &delayedFrameTimer{Device: null.New(null.Config{Features: gfx.FeatureTimestampQuery}), duration: 2 * frameBudget}
	r, err := New(d, Config{AdaptiveFrameBudget: frameBudget, NoBackgroundPrewarm: true, Logger: quietLogger()})
	if err != nil {
		t.Fatal(err)
	}
	defer closeAll(t, r, d.Device)
	if err := r.PrewarmBuiltins(); err != nil {
		t.Fatal(err)
	}
	p := packet(nil, 0)
	draw := func(n int) {
		t.Helper()
		for range n {
			if err := r.Render(p); err != nil {
				t.Fatal(err)
			}
		}
	}
	draw(8)
	if d.calls != 0 {
		t.Fatal("timed startup")
	}
	draw(1)
	p.Views[0].Width = 128
	draw(2)
	if d.calls != 1 || r.AdaptiveStats().Samples != 0 {
		t.Fatal("reused a measurement across resize", d.calls, r.AdaptiveStats())
	}
	d.fail = true
	draw(4)
	if r.AdaptiveStats().Failures != 1 || r.stats.Frames != 15 || r.AdaptiveStats().Samples != 0 {
		t.Fatal("timing failure affected draw", r.AdaptiveStats())
	}
	d.fail = false
	draw(42)
	st := r.AdaptiveStats()
	if !st.Enabled || st.Scale != .75 || st.Changes != 1 || st.Samples < 8 || r.stats.OutputWidth != 128 || r.stats.InternalWidth != 96 {
		t.Fatal("high GPU cost", st, r.stats.InternalWidth)
	}
	d.duration = frameBudget / 8
	draw(330)
	st = r.AdaptiveStats()
	if st.Scale != 1 || st.Changes != 2 || st.LastGPU != d.duration || r.stats.OutputWidth != 128 || r.stats.InternalWidth != 128 {
		t.Fatal("low GPU cost", st)
	}
	draw(2)
	if !d.busy {
		t.Fatal("expected a pending measurement")
	}
	if err := r.Close(); err != nil || d.busy || d.discards != 1 {
		t.Fatal("timing leak", err, d.discards)
	}
}

func TestAdaptiveTimingUnavailable(t *testing.T) {
	r, d := newRenderer(t, null.Config{Features: gfx.FeatureTimestampQuery}, Config{AdaptiveFrameBudget: frameBudget})
	defer closeAll(t, r, d)
	if s := r.AdaptiveStats(); s.Enabled || s.Scale != 1 {
		t.Fatal(s)
	}
	if _, err := New(d, Config{AdaptiveFrameBudget: -1}); err == nil {
		t.Fatal("negative frame budget accepted")
	}
}

func TestVulkanAdaptiveFrameTiming(t *testing.T) {
	if os.Getenv("GOD3_GFX_BACKEND") != "vulkan" {
		t.Skip("requires Vulkan")
	}
	s := newStage(t, 128, 96, Config{AdaptiveFrameBudget: time.Second, AntiAliasing: AAOff, NoBackgroundPrewarm: true})
	if !s.r.dev.Caps().Features.Has(gfx.FeatureTimestampQuery) {
		t.Skip("adapter does not expose timestamps")
	}
	for range 24 {
		if err := s.r.Render(s.p); err != nil {
			t.Fatal(err)
		}
	}
	st := s.r.AdaptiveStats()
	if !st.Enabled || st.Samples == 0 || st.Failures != 0 || st.LastGPU <= 0 {
		t.Fatal(st)
	}
	t.Logf("%+v", st)
}

func TestAdaptiveProbeInterval(t *testing.T) {
	dev := &delayedFrameTimer{Device: null.New(null.Config{Features: gfx.FeatureTimestampQuery})}
	r, err := New(dev, Config{AdaptiveFrameBudget: frameBudget, NoBackgroundPrewarm: true, Logger: quietLogger()})
	if err != nil {
		t.Fatal(err)
	}
	defer closeAll(t, r, dev.Device)
	if err := r.PrewarmBuiltins(); err != nil {
		t.Fatal(err)
	}
	p := packet(nil, 0)
	r.cfg.DynamicGI.Enabled = true
	a := r.adaptive
	a.gi, a.width, a.height, a.scale = true, p.Views[0].Width, p.Views[0].Height, r.sceneScale()
	ready := false
	a.probes = func(bool) (time.Duration, bool, error) { return 7 * time.Millisecond, ready, nil }
	a.poll = func(bool) (time.Duration, bool, error) { return 12 * time.Millisecond, true, nil }
	a.begin(r, p)
	if a.stats.Samples != 0 || a.poll == nil || a.measure {
		t.Fatal("accepted partially timed submission")
	}
	ready = true
	a.begin(r, p)
	if a.stats.Samples != 1 || a.stats.LastGPU != 19*time.Millisecond || a.stats.LastGI != 7*time.Millisecond {
		t.Fatal(a.stats)
	}
	a.poll = func(bool) (time.Duration, bool, error) { return 40 * time.Millisecond, true, nil }
	r.cfg.DynamicGI.Enabled = false
	a.begin(r, p)
	if a.stats.Samples != 1 {
		t.Fatal("used stale GI costs after toggle")
	}
}

func TestVulkanAdaptiveProbeTiming(t *testing.T) { checkAdaptiveProbeTiming(t, gfx.BackendVulkan) }
func TestDX12AdaptiveProbeTiming(t *testing.T)   { checkAdaptiveProbeTiming(t, gfx.BackendDX12) }
func TestMetalAdaptiveProbeTiming(t *testing.T)  { checkAdaptiveProbeTiming(t, gfx.BackendMetal) }

func checkAdaptiveProbeTiming(t *testing.T, backend gfx.Backend) {
	if os.Getenv("GOD3_GFX_BACKEND") != string(backend) {
		t.Skipf("select GOD3_GFX_BACKEND=%s", backend)
	}
	s := newStage(t, 64, 48, Config{AdaptiveFrameBudget: time.Second, AntiAliasing: AAOff, NoBackgroundPrewarm: true, DynamicGI: GIConfig{Enabled: true, Quality: "low", Rays: 8, Bounces: 1, ProbeBudget: 1}})
	if !s.r.dev.Caps().Features.Has(gfx.FeatureTimestampQuery) {
		if s.r.AdaptiveStats().Enabled {
			t.Fatal("adaptive controller running without timestamps")
		}
		t.Log("timestamp queries unavailable, verified fixed resolution")
		return
	}
	s.p.Instances = packet([]gfx.MeshID{s.mesh(cube())}, 1).Instances
	for range 24 {
		s.p.Frame++
		if err := s.r.PrewarmFrame(s.p); err != nil {
			t.Fatal(err)
		}
		st := s.r.AdaptiveStats()
		if st.LastGI > 0 && st.LastGPU > st.LastGI && st.Failures == 0 {
			t.Logf("GI %s, full GPU frame %s", st.LastGI, st.LastGPU)
			return
		}
	}
	t.Fatal("missing GI interval", s.r.AdaptiveStats(), s.r.autoGI.active)
}
