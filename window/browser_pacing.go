package window

import "time"

// browserPacer selects whole requestAnimationFrame callbacks. Anchoring the
// deadline to the previous deadline keeps fractional refresh ratios stable.
type browserPacer struct {
	next time.Time
	fps  int32
}

func (b *browserPacer) ready(now time.Time, fps int32) bool {
	if fps != b.fps {
		b.next, b.fps = now, fps
	}
	if fps <= 0 {
		return true
	}
	step := time.Second / time.Duration(fps)
	// Allow for callback jitter when the cap matches the display.
	if b.next.Sub(now) > min(step/4, 3*time.Millisecond) {
		return false
	}
	b.next = b.next.Add(step)
	if !b.next.After(now) {
		// Discard missed frames after a stall or a hidden tab.
		b.next = now.Add(step)
	}
	return true
}
