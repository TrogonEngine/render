package window

import (
	"testing"

	"github.com/gogpu/gpucontext"
	"github.com/trogonengine/core"
)

type cursorStub struct {
	mode     gpucontext.CursorMode
	shape    gpucontext.CursorShape
	requests int
	decline  bool
}

func (c *cursorStub) SetCursorMode(m gpucontext.CursorMode) {
	c.requests++
	if !c.decline || m == gpucontext.CursorModeNormal {
		c.mode = m
	}
}
func (c *cursorStub) CursorMode() gpucontext.CursorMode  { return c.mode }
func (c *cursorStub) SetCursor(s gpucontext.CursorShape) { c.shape = s }

func TestMouseLookWithoutLock(t *testing.T) {
	for _, scale := range []float32{1, 1.5, 2} {
		var p Plugin
		c := cursorStub{decline: true}
		var tracker pointerTracker
		tracker.motion(100, 100, scale, cursorFree)
		p.syncPointerAtScale(&c, true, float64(scale))
		if c.shape != gpucontext.CursorNone || p.pointerMode.Load() != cursorFallback {
			t.Fatal("missing fallback")
		}
		var x, y float32
		for i := range 100 {
			p.syncPointerAtScale(&c, true, float64(scale))
			dx, dy := tracker.motion(float32(200+i*2), float32(200-i), scale, p.pointerMode.Load())
			x += dx
			y += dy
		}
		if x != 198 || y != -99 || c.requests != 1 {
			t.Fatal(scale, x, y, c.requests)
		}
		c.mode = gpucontext.CursorModeLocked
		p.syncPointerAtScale(&c, true, float64(scale))
		if dx, dy := tracker.motion(720, 450, scale, p.pointerMode.Load()); dx != 0 || dy != 0 || p.pointerMode.Load() != cursorLocked {
			t.Fatal("double motion on late grant")
		}
	}
}

func TestRefocusClickSwallowed(t *testing.T) {
	var s pointerTracker
	s.focus(true)
	if s.swallow(core.InputPress, 0) {
		t.Fatal("initial focus")
	}
	s.focus(false)
	s.focus(true)
	if !s.swallow(core.InputPress, 0) || !s.swallow(core.InputRelease, 0) || s.swallow(core.InputPress, 0) || s.swallow(core.InputRelease, 0) {
		t.Fatal("refocus click")
	}
}

func TestPauseUnlocksAndRelocks(t *testing.T) {
	var p Plugin
	var c cursorStub
	for _, want := range []uint32{cursorLocked, cursorFree, cursorLocked} {
		p.syncPointerAtScale(&c, want == cursorLocked, 1)
		if p.pointerMode.Load() != want || want == cursorFree && c.shape != gpucontext.CursorDefault {
			t.Fatal(want, c)
		}
	}
	if c.requests != 3 {
		t.Fatal(c.requests)
	}
}

func TestScaledX11AvoidsWarp(t *testing.T) {
	for _, tc := range []struct {
		x11   bool
		scale float64
		mode  gpucontext.CursorMode
	}{
		{true, 1, gpucontext.CursorModeLocked}, {true, 1.5, gpucontext.CursorModeConfined}, {true, 2, gpucontext.CursorModeConfined}, {false, 1.5, gpucontext.CursorModeLocked},
	} {
		p := Plugin{x11: tc.x11}
		var c cursorStub
		for range 60 {
			p.syncPointerAtScale(&c, true, tc.scale)
		}
		if c.requests != 1 || c.mode != tc.mode || p.PointerLocked() != (tc.mode == gpucontext.CursorModeLocked) {
			t.Fatal(tc, c)
		}
		if !p.PointerLocked() && c.shape != gpucontext.CursorNone {
			t.Fatal("cursor visible")
		}
		p.syncPointerAtScale(&c, false, tc.scale)
		if c.mode != gpucontext.CursorModeNormal || c.shape != gpucontext.CursorDefault {
			t.Fatal("menu retained cursor", tc, c)
		}
	}
}
