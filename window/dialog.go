package window

import "strings"

// ErrNoDialog reports that [ShowError] found no way to show a dialog
// here: no display, or none of the dialog programs it knows.
const ErrNoDialog = dialogError("window: no way to show a dialog here")

type dialogError string

func (e dialogError) Error() string { return string(e) }

// dialogArgv returns the command that shows an error dialog on goos, or
// nil when there is none. lookPath finds a program, as exec.LookPath does;
// getenv reads the environment. Windows needs no command (MessageBoxW).
//
// macOS: osascript, with the strings passed as arguments so that nothing
// needs quoting. Other Unix: kdialog, zenity or xmessage, the first found,
// and only when a display is set.
func dialogArgv(goos string, lookPath func(string) (string, error), getenv func(string) string, title, text string) []string {
	switch goos {
	case "windows":
		return nil
	case "darwin":
		p, err := lookPath("osascript")
		if err != nil {
			return nil
		}
		return []string{p,
			"-e", "on run argv",
			"-e", "display alert (item 1 of argv) message (item 2 of argv) as critical buttons {\"OK\"} default button 1",
			"-e", "end run",
			title, text}
	}
	if getenv("DISPLAY") == "" && getenv("WAYLAND_DISPLAY") == "" {
		return nil
	}
	if p, err := lookPath("kdialog"); err == nil {
		return []string{p, "--title", title, "--error", text}
	}
	if p, err := lookPath("zenity"); err == nil {
		return []string{p, "--error", "--no-markup", "--title", title, "--text", text}
	}
	if p, err := lookPath("xmessage"); err == nil {
		return []string{p, "-center", "-buttons", "OK:0", strings.TrimSpace(title + "\n\n" + text)}
	}
	return nil
}
