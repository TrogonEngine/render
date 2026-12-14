package window

import "testing"

// TestAppID: the window hands its application ID to gogpu, which sets it
// as the Wayland app ID and the X11 WM_CLASS.
func TestAppID(t *testing.T) {
	if got := New(Config{AppID: "io.github.example.Game"}).gc.AppID; got != "io.github.example.Game" {
		t.Fatalf("gogpu AppID %q", got)
	}
	if got := New(Config{}).gc.AppID; got != "" {
		t.Fatalf("default AppID %q", got)
	}
}
