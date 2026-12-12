package window

import (
	"errors"
	"slices"
	"testing"
)

// TestDialogCommand: the error dialog uses the platform's own program,
// passes the strings as arguments, and is not tried without a display.
func TestDialogCommand(t *testing.T) {
	have := func(names ...string) func(string) (string, error) {
		return func(n string) (string, error) {
			if slices.Contains(names, n) {
				return "/usr/bin/" + n, nil
			}
			return "", errors.New("not found")
		}
	}
	env := func(vars map[string]string) func(string) string { return func(k string) string { return vars[k] } }
	wayland := env(map[string]string{"WAYLAND_DISPLAY": "wayland-0"})
	const title, text = `god3 "x"`, "no GPU\nat all"

	for _, tc := range []struct {
		name   string
		goos   string
		look   func(string) (string, error)
		getenv func(string) string
		want   []string // argv[0] and the last argument
	}{
		{"kdialog first", "linux", have("kdialog", "zenity", "xmessage"), wayland, []string{"/usr/bin/kdialog", text}},
		{"zenity without markup", "linux", have("zenity", "xmessage"), wayland, []string{"/usr/bin/zenity", text}},
		{"xmessage last", "freebsd", have("xmessage"), env(map[string]string{"DISPLAY": ":0"}), []string{"/usr/bin/xmessage", title + "\n\n" + text}},
		{"no display", "linux", have("kdialog"), env(nil), nil},
		{"no program", "linux", have(), wayland, nil},
		{"macOS osascript with argv", "darwin", have("osascript"), env(nil), []string{"/usr/bin/osascript", text}},
		{"windows uses MessageBoxW", "windows", have(), env(nil), nil},
	} {
		argv := dialogArgv(tc.goos, tc.look, tc.getenv, title, text)
		if tc.want == nil {
			if argv != nil {
				t.Errorf("%s: argv = %q, want none", tc.name, argv)
			}
			continue
		}
		if len(argv) < 2 || argv[0] != tc.want[0] || argv[len(argv)-1] != tc.want[1] {
			t.Errorf("%s: argv = %q, want %s ... %q", tc.name, argv, tc.want[0], tc.want[1])
		}
		if tc.goos == "linux" && argv[0] == "/usr/bin/zenity" && !slices.Contains(argv, "--no-markup") {
			t.Errorf("%s: zenity would read the text as markup: %q", tc.name, argv)
		}
	}
}
