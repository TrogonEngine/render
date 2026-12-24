package window

import (
	"testing"
	"time"
)

func TestMaxFPSAtRunTime(t *testing.T) {
	p := New(Config{MaxFPS: 30})
	if p.MaxFPS() != 30 {
		t.Fatal(p.MaxFPS())
	}
	for in, want := range map[int]int{60: 60, 0: 0, -5: 0, int(^uint(0) >> 1): 1000} {
		if p.SetMaxFPS(in); p.MaxFPS() != want {
			t.Errorf("SetMaxFPS(%d) gives %d, want %d", in, p.MaxFPS(), want)
		}
	}
}

func TestLimitAtFirstDraw(t *testing.T) {
	p := New(Config{MaxFPS: 60, SwapchainPacing: true, NoVSync: true})
	if !p.limitAtDraw(true) {
		t.Fatal("first presentation must set the limiter deadline")
	}
	if p.limitAtDraw(false) {
		t.Fatal("missing draw must fall back to pacing updates")
	}
	p.noteDraw(time.Now(), true)
	if !p.limitAtDraw(false) || p.idle(true) {
		t.Fatal("presented frame should keep the limiter at draw time")
	}
	p.noteDraw(time.Now(), false)
	if p.limitAtDraw(false) || !p.idle(true) {
		t.Fatal("skipped draw must not cause a busy loop")
	}
	for _, cfg := range []Config{
		{SwapchainPacing: true},
		{NoVSync: true},
		{SwapchainPacing: true, NoVSync: true, RedrawOnChange: true},
		{SwapchainPacing: true, NoVSync: true, NeedsDraw: func() bool { return true }},
	} {
		other := New(cfg)
		if other.limitAtDraw(true) {
			t.Fatal("first draw changed the limiter for", cfg)
		}
		other.noteDraw(time.Now(), true)
		if other.limitAtDraw(false) {
			t.Fatal("continuous presentation unexpectedly enabled for", cfg)
		}
	}
}

func TestBrowserFrameCadence(t *testing.T) {
	for _, c := range []struct{ refresh, cap, want int }{
		{60, 0, 60}, {60, 120, 60}, {60, 60, 60}, {60, 30, 30},
		{120, 60, 60}, {144, 60, 60}, {60, 24, 24}, {60, 1, 1},
	} {
		var b browserPacer
		got := 0
		for i := range c.refresh {
			tick := time.Second * time.Duration(i) / time.Duration(c.refresh)
			if i%2 == 0 {
				tick += time.Millisecond
			}
			if b.ready(time.Unix(0, int64(tick)), int32(c.cap)) {
				got++
			}
		}
		if got != c.want {
			t.Errorf("%d Hz, cap %d: got %d frames, want %d", c.refresh, c.cap, got, c.want)
		}
	}
}

func TestBrowserFrameResumeAndRateChange(t *testing.T) {
	var b browserPacer
	now := time.Unix(0, 0)
	if !b.ready(now, 30) || b.ready(now.Add(time.Millisecond), 30) {
		t.Fatal("early callback passed the cap")
	}
	now = now.Add(time.Minute)
	if !b.ready(now, 30) || b.ready(now.Add(time.Millisecond), 30) {
		t.Fatal("stall triggered a catch-up burst")
	}
	if !b.ready(now, 60) || !b.ready(now, 0) || !b.ready(now, 30) {
		t.Fatal("new rate inherited an old deadline")
	}
}
