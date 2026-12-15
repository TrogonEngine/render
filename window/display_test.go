package window

import (
	"errors"
	"math/rand/v2"
	"slices"
	"testing"
	"time"

	"github.com/trogonengine/core"
	gogpu "github.com/trogonengine/platform"
)

// TestSnapUnderCapAndVRR feeds the real clock frames that come 1 ms early or
// late and counts those that run the ideal number of ticks (§15.1).
func TestSnapUnderCapAndVRR(t *testing.T) {
	const tickRate = 60
	for _, tt := range []struct {
		name     string
		cap      int
		monitors []float64
		actual   float64 // the rate presents really come at
	}{
		{"144 Hz, no cap", 0, []float64{144}, 144},
		{"144 Hz display beside a 60 Hz one", 0, []float64{60, 144}, 144},
		{"VRR at cap 60", 60, []float64{144}, 60},
		{"VRR at cap 30", 30, []float64{144}, 30},
		{"cap above the refresh rate", 240, []float64{144}, 144},
		{"60 Hz, no cap", 0, []float64{60}, 60},
		{"59.94 Hz, no cap", 0, []float64{59.94}, 59.94},
	} {
		t.Run(tt.name, func(t *testing.T) {
			p := New(Config{MaxFPS: tt.cap})
			var list []gogpu.Monitor
			for _, hz := range tt.monitors {
				list = append(list, gogpu.Monitor{Name: "m", RefreshRate: hz})
			}
			p.setMonitors(list)
			app := core.NewApp()
			if err := app.Start(); err != nil {
				t.Fatal(err)
			}
			defer func() { _ = app.Shutdown() }()
			app.Clock().SetSnap(core.DefaultSnap)

			rng := rand.New(rand.NewPCG(1, 2))
			frame := func(i int) time.Duration {
				jitter := time.Duration(rng.Int64N(int64(2*time.Millisecond))) - time.Millisecond
				return time.Duration(float64(i)*float64(time.Second)/tt.actual) + jitter
			}
			// A display a hair off the tick rate runs one tick a frame.
			rate := tt.actual
			if rate > 59 && rate < 61 {
				rate = 60
			}
			const warm, frames = 200, 5000
			last, good := frame(0), 0
			var counts []int
			for i := 1; i <= warm+frames; i++ {
				now := frame(i)
				before := app.Clock().Tick()
				if err := app.FrameUpdate(p.pace(now - last)); err != nil {
					t.Fatal(err)
				}
				last = now
				if i > warm {
					counts = append(counts, int(app.Clock().Tick()-before))
				}
			}
			// The phase against the tick boundary is free; the pattern is not.
			for phase := range 24 {
				n := 0
				for i, got := range counts {
					at := func(k int) int { return int((float64(k) + float64(phase)/24 + 1e-6) * tickRate / rate) }
					if got == at(i+1)-at(i) {
						n++
					}
				}
				good = max(good, n)
			}
			if good < frames*99/100 {
				t.Errorf("%d of %d frames ran the ideal number of ticks", good, frames)
			}
		})
	}
}

func TestPacerKeepsWallTime(t *testing.T) {
	unit := []time.Duration{period(144)}
	for _, mean := range []time.Duration{6900 * time.Microsecond, 7100 * time.Microsecond, 9 * time.Millisecond} {
		var p pacer
		var real, given time.Duration
		for range 10000 {
			real += mean
			given += p.snap(mean, unit)
			if off := (real - given).Abs(); off > unit[0] {
				t.Fatalf("frames of %v: %v off after %v", mean, off, real)
			}
		}
	}
	var p pacer
	for range 100 {
		p.snap(unit[0], unit)
	}
	if got := p.snap(400*time.Millisecond, unit); got != 400*time.Millisecond {
		t.Errorf("a 400 ms hitch became %v", got)
	}
	if got := p.snap(-time.Second, unit); got != -time.Second {
		t.Errorf("a negative delta became %v; the clock handles it", got)
	}
}

type fakeDisplay struct {
	names      []string
	on         string
	fullscreen bool
	moves      int
}

func (f *fakeDisplay) Monitors() ([]gogpu.Monitor, error) { return nil, gogpu.ErrDisplayUnsupported }
func (f *fakeDisplay) SetFullscreen(on bool)              { f.fullscreen, f.on = on, "" }
func (f *fakeDisplay) IsFullscreen() bool                 { return f.fullscreen }
func (f *fakeDisplay) SetFullscreenOn(name string) error {
	if !slices.Contains(f.names, name) {
		return errors.New("no such display")
	}
	f.fullscreen, f.on = true, name
	f.moves++
	return nil
}

// TestWindowPlacementClamp covers the display a player saved: there, moved to
// while fullscreen, and unplugged since (§15.11).
func TestWindowPlacementClamp(t *testing.T) {
	p := New(Config{})
	d := &fakeDisplay{names: []string{"DP-1", "DP-2"}}
	p.display = d

	if err := p.SetFullscreenMonitor("DP-2"); err != nil || d.fullscreen {
		t.Fatalf("choosing a display: error %v, fullscreen %v", err, d.fullscreen)
	}
	if err := p.SetFullscreen(true); err != nil || d.on != "DP-2" {
		t.Errorf("fullscreen on %q, error %v", d.on, err)
	}
	if err := p.SetFullscreenMonitor("DP-1"); err != nil || d.on != "DP-1" {
		t.Errorf("moved to %q, error %v", d.on, err)
	}
	if err := p.SetFullscreen(false); err != nil || d.fullscreen {
		t.Errorf("still fullscreen, error %v", err)
	}

	d.names, d.moves = []string{"DP-2"}, 0
	if err := p.SetFullscreen(true); err == nil || !p.Fullscreen() || d.on != "" || d.moves != 0 {
		t.Errorf("with DP-1 unplugged: fullscreen %v on %q, error %v", d.fullscreen, d.on, err)
	}
}

func TestMonitorOrder(t *testing.T) {
	p := New(Config{})
	if p.Monitors() != nil || len(p.MonitorNames()) != 0 {
		t.Error("displays listed before any were read")
	}
	list := []gogpu.Monitor{{Name: "right", X: 1920}, {Name: "left", X: -1920}, {Name: "main", Primary: true}}
	p.setMonitors(list)
	if got := p.MonitorNames(); !slices.Equal(got, []string{"main", "left", "right"}) {
		t.Errorf("order %v", got)
	}
	if list[0].Name != "right" {
		t.Error("the caller's list was reordered")
	}
	old := p.monitors.Load()
	if p.setMonitors(list); p.monitors.Load() != old {
		t.Error("an unchanged list was stored again")
	}
}
