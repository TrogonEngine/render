package window

import (
	"fmt"
	"reflect"
	"testing"

	"github.com/gogpu/gpucontext"
	gogpu "github.com/trogonengine/platform"

	"github.com/trogonengine/core"
)

type imeEvents struct {
	gpucontext.NullEventSource
	update   func(gpucontext.IMEState)
	end      func(string)
	canceled func()
	disabled func()
	del      func(gpucontext.IMEDeleteSurroundingEvent)
}

func (e *imeEvents) OnIMECompositionUpdate(fn func(gpucontext.IMEState)) { e.update = fn }
func (e *imeEvents) OnIMECompositionEnd(fn func(string))                 { e.end = fn }
func (e *imeEvents) OnIMECanceled(fn func())                             { e.canceled = fn }
func (e *imeEvents) OnIMEDisabled(fn func())                             { e.disabled = fn }
func (e *imeEvents) OnIMEDeleteSurrounding(fn func(gpucontext.IMEDeleteSurroundingEvent)) {
	e.del = fn
}

func TestBindIME(t *testing.T) {
	es := &imeEvents{}
	var got []core.InputEvent
	bindIME(es, func(ev core.InputEvent) { got = append(got, ev) })

	es.update(gpucontext.IMEState{Composing: true, CompositionText: "給水", Cursor: gpucontext.IMETextRange{Start: 3, End: 6}})
	es.update(gpucontext.IMEState{Composing: true, CompositionText: "ぽ", Cursor: gpucontext.IMETextRange{Start: -1, End: -1}})
	es.update(gpucontext.IMEState{Composing: true, CompositionText: "x", Cursor: gpucontext.IMETextRange{Start: 5, End: 5}}) // invalid
	es.end("ポ")
	es.canceled()
	es.disabled()
	es.del(gpucontext.IMEDeleteSurroundingEvent{Before: 3, After: 1})
	es.del(gpucontext.IMEDeleteSurroundingEvent{Before: -1})

	var c core.Composition
	var trace []string
	for _, ev := range got {
		switch code := c.Apply(ev); code {
		case core.ComposeNone:
			trace = append(trace, fmt.Sprintf("text %c", rune(ev.X)))
		case core.ComposeRune:
		case core.ComposeBegin:
			trace = append(trace, fmt.Sprintf("begin %v %v", ev.X, ev.Y))
		default:
			trace = append(trace, fmt.Sprintf("code %d %v %v", code, ev.X, ev.Y))
		}
		if c.Active {
			trace = append(trace, "preedit "+c.Text)
		}
	}
	want := []string{
		"begin 3 6", "preedit ", "preedit 給", "preedit 給水",
		"begin -1 -1", "preedit ", "preedit ぽ",
		"code 2 0 0", "text ポ", "code 3 0 0", "code 3 0 0", "code 4 3 1",
	}
	if !reflect.DeepEqual(trace, want) {
		t.Fatalf("got %q\nwant %q", trace, want)
	}

	// A source without the IME extension still gets composition.
	plain := &struct{ gpucontext.NullEventSource }{}
	bindIME(plain, func(core.InputEvent) {})
}

type fakeIME struct{ calls []string }

func (f *fakeIME) SetIMEEnabled(on bool) { f.calls = append(f.calls, fmt.Sprint("enabled ", on)) }
func (f *fakeIME) SetIMECursorArea(a gpucontext.IMECursorArea) {
	f.calls = append(f.calls, fmt.Sprintf("area %v %v %v %v", a.X, a.Y, a.Width, a.Height))
}
func (f *fakeIME) SetIMEContentType(p gpucontext.ContentPurpose, h gpucontext.ContentHint) {
	f.calls = append(f.calls, fmt.Sprintf("content %v %v", p, h))
}
func (f *fakeIME) SetIMESurroundingText(s gpucontext.IMESurroundingText) {
	f.calls = append(f.calls, fmt.Sprintf("surrounding %q %d %d", s.Text, s.Cursor, s.Anchor))
}
func (f *fakeIME) CancelIME()                                  { f.calls = append(f.calls, "cancel") }
func (f *fakeIME) IMECapabilities() gpucontext.IMECapabilities { return 0 }

func TestTextInputAdapter(t *testing.T) {
	f := &fakeIME{}
	scale := 2.0
	ti := textInput{ctrl: f, scale: func() float64 { return scale }}
	ti.SetTextInput(true)
	ti.SetTextInputArea(20, 40, 4, 34)
	scale = 0
	ti.SetTextInputArea(20, 40, 4, 34)
	ti.SetTextInputSurrounding("給水", 6, 3)
	ti.CancelComposition()
	ti.SetTextInput(false)
	want := []string{
		"enabled true", "content Normal None", "area 10 20 2 17", "area 20 40 4 34",
		`surrounding "給水" 6 3`, "cancel", "enabled false",
	}
	if !reflect.DeepEqual(f.calls, want) {
		t.Fatalf("got %q\nwant %q", f.calls, want)
	}
}

func TestPluginTextInput(t *testing.T) {
	// Before Run the App keeps IME configuration for its window.
	p := &Plugin{gp: gogpu.NewApp(gogpu.DefaultConfig())}
	p.SetTextInput(true)
	p.SetTextInputArea(1, 2, 3, 4)
	p.SetTextInputSurrounding("a", 1, 1)
	p.CancelComposition()
	p.SetTextInput(false)
}
