package window

import (
	"time"

	"github.com/gogpu/gpucontext"

	"github.com/trogonengine/core"
	"github.com/trogonengine/core/contracts/platform"
)

// bindInput pushes gogpu's keyboard, mouse, scroll and focus events into
// the App's input queue, which the App drains once per tick (§3). gogpu
// calls these on the main thread; [core.Input.Push] may be called from
// any goroutine.
//
// Keys are physical positions: gogpu maps them from scan codes, and
// hidKey maps gogpu's codes to the HID usage IDs of [platform.Key].
// Pointer positions are converted from gogpu's logical units to physical
// pixels. Relative motion is the difference of two positions, which stops
// at the window's edge; while the pointer is locked
// ([Plugin.SetPointerLocked]) it is the platform's relative motion
// instead (see lockedMotion). Both carry the OS's pointer acceleration:
// gogpu does not read raw motion yet (§15.14).
//
// gogpu keeps one callback per event, so the plugin owns these slots; a
// UI library that needs the same events gets them from core.Input.
func (p *Plugin) bindInput(in *core.Input) {
	es := p.gp.EventSource()
	push := func(ev core.InputEvent) { in.PushAt(ev, time.Now()) }
	es.OnResize(func(int, int) { p.eventThread() })
	key := func(kind core.InputKind) func(gpucontext.Key, gpucontext.Modifiers) {
		return func(k gpucontext.Key, _ gpucontext.Modifiers) {
			p.eventThread()
			if code, ok := hidKey(k); ok {
				push(core.InputEvent{Kind: kind, Device: core.DeviceKeyboard, Code: code})
			} else {
				p.count(func(s *Stats) { s.UnknownKeys++ })
			}
		}
	}
	es.OnKeyPress(key(core.InputPress))
	es.OnKeyRelease(key(core.InputRelease))

	if p.cfg.TextInput {
		es.OnTextInput(func(s string) {
			for _, r := range s {
				push(core.InputEvent{Kind: core.InputText, Device: core.DeviceKeyboard, X: float32(r)})
			}
		})
		bindIME(es, func(ev core.InputEvent) { p.eventThread(); push(ev) })
	}
	var tracker pointerTracker
	pointer := func(x, y float64) {
		p.eventThread()
		scale := p.gp.ScaleFactor()
		px, py := float32(x*scale), float32(y*scale)
		if dx, dy := tracker.motion(float32(x), float32(y), float32(scale), p.pointerMode.Load()); dx != 0 || dy != 0 {
			push(core.InputEvent{Kind: core.InputMotion, Device: core.DeviceMouse, X: dx, Y: dy})
		}
		push(core.InputEvent{Kind: core.InputPointer, Device: core.DeviceMouse, X: px, Y: py})
	}
	es.OnMouseMove(pointer)
	if pes, ok := es.(gpucontext.PointerEventSource); ok {
		pes.OnPointer(func(ev gpucontext.PointerEvent) {
			if ev.Type == gpucontext.PointerMove && ev.PointerType == gpucontext.PointerTypeMouse && p.pointerMode.Load() == cursorLocked {
				if dx, dy := lockedMotion(ev); dx != 0 || dy != 0 {
					push(core.InputEvent{Kind: core.InputMotion, Device: core.DeviceMouse, X: dx, Y: dy})
				}
			}
		})
	}
	button := func(kind core.InputKind) func(gpucontext.MouseButton, float64, float64) {
		return func(b gpucontext.MouseButton, x, y float64) {
			p.eventThread()
			if tracker.swallow(kind, uint16(b)) {
				return
			}
			pointer(x, y)
			push(core.InputEvent{Kind: kind, Device: core.DeviceMouse, Code: uint16(b)})
		}
	}
	es.OnMousePress(button(core.InputPress))
	es.OnMouseRelease(button(core.InputRelease))
	es.OnScroll(func(dx, dy float64) {
		p.eventThread()
		push(core.InputEvent{Kind: core.InputScroll, Device: core.DeviceMouse, X: float32(dx), Y: float32(dy)})
	})
	es.OnFocus(func(focused bool) {
		p.eventThread()
		tracker.focus(focused)
		var x float32
		if focused {
			x = 1
		}
		push(core.InputEvent{Kind: core.InputFocus, X: x})
	})
}

// hidKey returns the HID usage ID of gogpu's key k.
func hidKey(k gpucontext.Key) (platform.Key, bool) {
	switch {
	case k >= gpucontext.KeyA && k <= gpucontext.KeyZ:
		return platform.KeyA + platform.Key(k-gpucontext.KeyA), true
	case k == gpucontext.Key0:
		return platform.Key0, true
	case k >= gpucontext.Key1 && k <= gpucontext.Key9:
		return platform.Key1 + platform.Key(k-gpucontext.Key1), true
	case k >= gpucontext.KeyF1 && k <= gpucontext.KeyF12:
		return platform.KeyF1 + platform.Key(k-gpucontext.KeyF1), true
	case k >= gpucontext.KeyF13 && k <= gpucontext.KeyF24:
		return platform.KeyF13 + platform.Key(k-gpucontext.KeyF13), true
	case k >= gpucontext.KeyNumpad1 && k <= gpucontext.KeyNumpad9:
		return platform.KeyNumpad1 + platform.Key(k-gpucontext.KeyNumpad1), true
	}
	return hidKeyNamed(k)
}

// hidKeyNamed maps the gogpu keys outside the ranges hidKey computes.
func hidKeyNamed(k gpucontext.Key) (platform.Key, bool) {
	switch k {
	case gpucontext.KeyEscape:
		return platform.KeyEscape, true
	case gpucontext.KeyTab:
		return platform.KeyTab, true
	case gpucontext.KeyBackspace:
		return platform.KeyBackspace, true
	case gpucontext.KeyEnter:
		return platform.KeyEnter, true
	case gpucontext.KeySpace:
		return platform.KeySpace, true
	case gpucontext.KeyInsert:
		return platform.KeyInsert, true
	case gpucontext.KeyDelete:
		return platform.KeyDelete, true
	case gpucontext.KeyHome:
		return platform.KeyHome, true
	case gpucontext.KeyEnd:
		return platform.KeyEnd, true
	case gpucontext.KeyPageUp:
		return platform.KeyPageUp, true
	case gpucontext.KeyPageDown:
		return platform.KeyPageDown, true
	case gpucontext.KeyLeft:
		return platform.KeyLeft, true
	case gpucontext.KeyRight:
		return platform.KeyRight, true
	case gpucontext.KeyUp:
		return platform.KeyUp, true
	case gpucontext.KeyDown:
		return platform.KeyDown, true
	case gpucontext.KeyLeftShift:
		return platform.KeyLeftShift, true
	case gpucontext.KeyRightShift:
		return platform.KeyRightShift, true
	case gpucontext.KeyLeftControl:
		return platform.KeyLeftControl, true
	case gpucontext.KeyRightControl:
		return platform.KeyRightControl, true
	case gpucontext.KeyLeftAlt:
		return platform.KeyLeftAlt, true
	case gpucontext.KeyRightAlt:
		return platform.KeyRightAlt, true
	case gpucontext.KeyLeftSuper:
		return platform.KeyLeftSuper, true
	case gpucontext.KeyRightSuper:
		return platform.KeyRightSuper, true
	case gpucontext.KeyMinus:
		return platform.KeyMinus, true
	case gpucontext.KeyEqual:
		return platform.KeyEqual, true
	case gpucontext.KeyLeftBracket:
		return platform.KeyLeftBracket, true
	case gpucontext.KeyRightBracket:
		return platform.KeyRightBracket, true
	case gpucontext.KeyBackslash:
		return platform.KeyBackslash, true
	case gpucontext.KeySemicolon:
		return platform.KeySemicolon, true
	case gpucontext.KeyApostrophe:
		return platform.KeyApostrophe, true
	case gpucontext.KeyGrave:
		return platform.KeyGrave, true
	case gpucontext.KeyComma:
		return platform.KeyComma, true
	case gpucontext.KeyPeriod:
		return platform.KeyPeriod, true
	case gpucontext.KeySlash:
		return platform.KeySlash, true
	case gpucontext.KeyIntlBackslash:
		return platform.KeyIntlBackslash, true
	case gpucontext.KeyIntlYen:
		return platform.KeyIntlYen, true
	case gpucontext.KeyNumpad0:
		return platform.KeyNumpad0, true
	case gpucontext.KeyNumpadDecimal:
		return platform.KeyNumpadDecimal, true
	case gpucontext.KeyNumpadDivide:
		return platform.KeyNumpadDivide, true
	case gpucontext.KeyNumpadMultiply:
		return platform.KeyNumpadMultiply, true
	case gpucontext.KeyNumpadSubtract:
		return platform.KeyNumpadSubtract, true
	case gpucontext.KeyNumpadAdd:
		return platform.KeyNumpadAdd, true
	case gpucontext.KeyNumpadEnter:
		return platform.KeyNumpadEnter, true
	case gpucontext.KeyNumpadEqual:
		return platform.KeyNumpadEqual, true
	case gpucontext.KeyNumpadComma:
		return platform.KeyNumpadComma, true
	case gpucontext.KeyCapsLock:
		return platform.KeyCapsLock, true
	case gpucontext.KeyScrollLock:
		return platform.KeyScrollLock, true
	case gpucontext.KeyNumLock:
		return platform.KeyNumLock, true
	case gpucontext.KeyPrintScreen:
		return platform.KeyPrintScreen, true
	case gpucontext.KeyPause:
		return platform.KeyPause, true
	case gpucontext.KeyContextMenu:
		return platform.KeyContextMenu, true
	}
	return 0, false
}

// eventThread counts a window event by the OS thread gogpu delivered it on,
// compared with the update callback's.
func (p *Plugin) eventThread() {
	upd := p.updateThread.Load()
	if upd == 0 {
		return
	}
	on := threadID() == upd
	p.count(func(s *Stats) {
		if on {
			s.EventsOnUpdateThread++
		} else {
			s.EventsOffUpdateThread++
		}
	})
}

// lockedMotion is the relative motion of a pointer event while the pointer
// is locked. gogpu reports it as the platform gives it: Wayland's
// relative-pointer deltas, or the distance from the centre the cursor is
// warped back to on Windows and X11. Both are after pointer acceleration;
// raw (unaccelerated) motion needs gogpu to read it (WM_INPUT, XInput2,
// the unaccelerated Wayland deltas).
func lockedMotion(ev gpucontext.PointerEvent) (dx, dy float32) {
	return float32(ev.DeltaX), float32(ev.DeltaY)
}

// All callbacks for a single tracker are delivered on the event thread.
type pointerTracker struct {
	x, y                           float32
	have, lost, refocused, blocked bool
	button                         uint16
	mode                           uint32
}

func (t *pointerTracker) focus(on bool) {
	t.have = false
	if !on {
		t.lost = true
		t.blocked = false
	}
	if on && t.lost {
		t.refocused = true
		t.lost = false
	}
}

func (t *pointerTracker) swallow(kind core.InputKind, button uint16) bool {
	if kind == core.InputPress && t.refocused {
		t.refocused = false
		t.blocked = true
		t.button = button
		return true
	}
	if t.blocked && button == t.button {
		if kind == core.InputRelease {
			t.blocked = false
		}
		return true
	}
	return false
}

// Position events are logical. Match gogpu's relative look units when
// falling back, but retain physical deltas for ordinary UI input.
func (t *pointerTracker) motion(x, y, scale float32, mode uint32) (float32, float32) {
	var dx, dy float32
	if t.have && t.mode == mode && mode != cursorLocked {
		dx, dy = x-t.x, y-t.y
		if mode == cursorFree {
			dx *= scale
			dy *= scale
		}
	}
	t.x, t.y, t.have, t.mode = x, y, true, mode
	return dx, dy
}
