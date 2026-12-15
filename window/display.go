package window

import (
	"cmp"
	"context"
	"errors"
	"math"
	"slices"
	"time"

	"github.com/gogpu/gpucontext"
	gogpu "github.com/trogonengine/platform"

	"github.com/trogonengine/core"
	"github.com/trogonengine/core/contracts/platform"
)

// Monitor is one connected display.
type Monitor = gogpu.Monitor

// displayHost is the part of gogpu's App this file uses.
type displayHost interface {
	Monitors() ([]gogpu.Monitor, error)
	SetFullscreen(bool)
	SetFullscreenOn(name string) error
	IsFullscreen() bool
}

// monitorPoll is how often the display list is read again: a display can be
// plugged in or change its mode at any time.
const monitorPoll = 5 * time.Second

// watchMonitors keeps the display list fresh until ctx ends. The query is a
// round trip to the display server, so it never runs on a frame.
func (p *Plugin) watchMonitors(ctx context.Context) error {
	tick := time.NewTicker(monitorPoll)
	defer tick.Stop()
	for {
		list, err := p.display.Monitors()
		if errors.Is(err, gogpu.ErrDisplayUnsupported) {
			return nil
		}
		if err != nil {
			p.log.Warn("window: the displays are unknown", "err", err)
		}
		p.setMonitors(list)
		select {
		case <-ctx.Done():
			return nil
		case <-tick.C:
		}
	}
}

// setMonitors stores the list with the main display first, then left to right.
func (p *Plugin) setMonitors(list []gogpu.Monitor) {
	list = slices.Clone(list)
	slices.SortStableFunc(list, func(a, b gogpu.Monitor) int {
		if a.Primary != b.Primary {
			if a.Primary {
				return -1
			}
			return 1
		}
		return cmp.Or(cmp.Compare(a.X, b.X), cmp.Compare(a.Y, b.Y))
	})
	if old := p.monitors.Load(); old != nil && slices.Equal(*old, list) {
		return
	}
	p.monitors.Store(&list)
}

// Monitors returns the connected displays as of the last few seconds, the
// main one first, or nil where the platform can't list them. The slice is
// shared: do not change it.
func (p *Plugin) Monitors() []Monitor {
	if list := p.monitors.Load(); list != nil {
		return *list
	}
	return nil
}

// MonitorNames returns the names of [Plugin.Monitors].
func (p *Plugin) MonitorNames() []string {
	list := p.Monitors()
	names := make([]string, len(list))
	for i, m := range list {
		names[i] = m.Name
	}
	return names
}

// SetFullscreenMonitor chooses the display [Plugin.SetFullscreen] uses; empty
// means the one the window is on. A window already fullscreen moves there. The
// choice is kept when that display is missing, and the error says so.
func (p *Plugin) SetFullscreenMonitor(name string) error {
	p.fullscreenOn = name
	if name == "" || !p.display.IsFullscreen() {
		return nil
	}
	return p.display.SetFullscreenOn(name)
}

// SetFullscreen enters or leaves fullscreen. When the chosen display is gone
// the window goes fullscreen where it is, and the error says why.
func (p *Plugin) SetFullscreen(on bool) error {
	if !on || p.fullscreenOn == "" {
		p.display.SetFullscreen(on)
		return nil
	}
	err := p.display.SetFullscreenOn(p.fullscreenOn)
	if err != nil {
		p.display.SetFullscreen(true)
	}
	return err
}

// Fullscreen reports whether the window is fullscreen.
func (p *Plugin) Fullscreen() bool { return p.display.IsFullscreen() }

// SetVSync turns waiting for the display on or off from the next frame on. It
// may be called from any goroutine.
func (p *Plugin) SetVSync(on bool) error {
	p.vsync.Store(on)
	p.gp.SetVSync(on)
	return nil
}

// VSync reports whether presents wait for the display.
func (p *Plugin) VSync() bool { return p.vsync.Load() }

// KeyLabel returns the character the active keyboard layout prints on a key,
// or "" when it prints none or the platform can't tell. Call it from a system
// of the update half.
func (p *Plugin) KeyLabel(key platform.Key) string {
	for k := gpucontext.KeyUnknown + 1; k <= gpucontext.KeyContextMenu; k++ {
		if code, ok := hidKey(k); ok && code == key {
			return p.gp.KeyLabel(k)
		}
	}
	return ""
}

// pace returns the frame delta the clock should see.
func (p *Plugin) pace(dt time.Duration) time.Duration {
	p.periods = p.periods[:0]
	fps := float64(p.maxFPS.Load())
	if fps > 0 {
		p.periods = append(p.periods, period(fps))
	}
	if p.vsync.Load() {
		for _, m := range p.Monitors() {
			// A display no faster than the cap paces the frames, not the cap.
			if m.RefreshRate >= 1 && (fps == 0 || m.RefreshRate <= fps) {
				p.periods = append(p.periods, period(m.RefreshRate))
			}
		}
	}
	return p.pacer.snap(dt, p.periods)
}

// period rounds up, so whole frames never fall a nanosecond short of a tick.
func period(rate float64) time.Duration {
	return time.Duration(math.Ceil(float64(time.Second) / rate))
}

// pacer gives frames that arrive at a steady rate, a little early or late,
// exactly the length of that rate's period. Without it a tick boundary near a
// frame boundary makes the ticks per frame uneven, which shows as judder.
type pacer struct {
	average time.Duration // over about 32 frames; zero before the first
	ahead   time.Duration // real time minus the time given out
}

// snap returns dt, or the whole number of periods it stands for when frames
// average a multiple of one of periods. The difference from real time is
// remembered, and is given back one period at a time before it reaches one, so
// the game's time never drifts from the wall's.
func (p *pacer) snap(dt time.Duration, periods []time.Duration) time.Duration {
	if dt <= 0 {
		return dt
	}
	if p.average == 0 {
		p.average = dt
	} else {
		p.average += (dt - p.average) / 32
	}
	unit := p.period(periods)
	if unit == 0 || dt > 8*unit {
		// Not paced by anything known, or a hitch: give out what is owed too.
		out := max(dt+p.ahead, 0)
		p.ahead += dt - out
		return out
	}
	n := (dt + unit/2) / unit
	p.ahead += dt - n*unit
	if limit := unit * 3 / 4; p.ahead > limit {
		n++
		p.ahead -= unit
	} else if p.ahead < -limit && n > 0 {
		n--
		p.ahead += unit
	}
	return n * unit
}

// period returns the candidate the average frame is nearest to a multiple of,
// within 4%, or zero.
func (p *pacer) period(periods []time.Duration) time.Duration {
	for n := time.Duration(1); n <= 4; n++ {
		for _, unit := range periods {
			if off := p.average - n*unit; off.Abs() <= n*unit/25 {
				return unit
			}
		}
	}
	return 0
}

// startDisplay starts watching the displays.
func (p *Plugin) startDisplay(app *core.App) error {
	g, err := app.NewTaskGroup("window.display", nil)
	if err != nil {
		return err
	}
	return g.Go("monitors", p.watchMonitors)
}
