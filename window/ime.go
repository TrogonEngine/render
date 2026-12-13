package window

import (
	"github.com/gogpu/gpucontext"

	"github.com/trogonengine/core"
	"github.com/trogonengine/core/contracts/platform"
)

// bindIME pushes gogpu's input method events as [core.InputCompose] and
// committed text as [core.InputText] (U7a, U7b). It is bound with text
// input, after OnTextInput.
func bindIME(es gpucontext.EventSource, push func(core.InputEvent)) {
	compose := func(code core.ComposeCode, x, y float32) {
		push(core.InputEvent{Kind: core.InputCompose, Device: core.DeviceKeyboard, Code: uint16(code), X: x, Y: y})
	}
	es.OnIMECompositionUpdate(func(s gpucontext.IMEState) {
		if !s.IsValid() {
			return
		}
		start, end := s.Cursor.Start, s.Cursor.End
		if !s.HasCursor() {
			start, end = -1, -1
		}
		for _, ev := range core.ComposeEvents(s.CompositionText, start, end) {
			push(ev)
		}
	})
	es.OnIMECompositionEnd(func(committed string) {
		compose(core.ComposeEnd, 0, 0)
		for _, r := range committed {
			push(core.InputEvent{Kind: core.InputText, Device: core.DeviceKeyboard, X: float32(r)})
		}
	})
	ime, ok := es.(gpucontext.IMEEventSource)
	if !ok {
		return
	}
	ime.OnIMECanceled(func() { compose(core.ComposeCancel, 0, 0) })
	ime.OnIMEDisabled(func() { compose(core.ComposeCancel, 0, 0) })
	ime.OnIMEDeleteSurrounding(func(d gpucontext.IMEDeleteSurroundingEvent) {
		if d.IsValid() {
			compose(core.ComposeDelete, float32(min(d.Before, 1<<24)), float32(min(d.After, 1<<24)))
		}
	})
}

// textInput adapts an IME controller to [platform.TextInput], converting
// framebuffer pixels to the controller's logical units.
type textInput struct {
	ctrl  gpucontext.IMEController
	scale func() float64
}

func (t textInput) SetTextInput(on bool) {
	t.ctrl.SetIMEEnabled(on)
	if on {
		t.ctrl.SetIMEContentType(gpucontext.ContentPurposeNormal, gpucontext.ContentHintNone)
	}
}

func (t textInput) SetTextInputArea(x, y, w, h float32) {
	s := t.scale()
	if s <= 0 {
		s = 1
	}
	t.ctrl.SetIMECursorArea(gpucontext.IMECursorArea{X: float64(x) / s, Y: float64(y) / s, Width: float64(w) / s, Height: float64(h) / s})
}

func (t textInput) SetTextInputSurrounding(text string, caret, anchor int) {
	t.ctrl.SetIMESurroundingText(gpucontext.IMESurroundingText{Text: text, Cursor: caret, Anchor: anchor})
}

func (t textInput) CancelComposition() { t.ctrl.CancelIME() }

func (p *Plugin) textInput() textInput { return textInput{ctrl: p.gp, scale: p.gp.ScaleFactor} }

// SetTextInput implements [platform.TextInput].
func (p *Plugin) SetTextInput(on bool) { p.textInput().SetTextInput(on) }

// SetTextInputArea implements [platform.TextInput].
func (p *Plugin) SetTextInputArea(x, y, w, h float32) { p.textInput().SetTextInputArea(x, y, w, h) }

// SetTextInputSurrounding implements [platform.TextInput].
func (p *Plugin) SetTextInputSurrounding(text string, caret, anchor int) {
	p.textInput().SetTextInputSurrounding(text, caret, anchor)
}

// CancelComposition implements [platform.TextInput].
func (p *Plugin) CancelComposition() { p.textInput().CancelComposition() }

var (
	_ platform.TextInput = (*Plugin)(nil)
	_ platform.TextInput = textInput{}
)
