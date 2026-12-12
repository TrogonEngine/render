//go:build !windows

package window

import (
	"os"
	"os/exec"
	"runtime"
)

// ShowError shows a modal error dialog and waits until it is closed, for
// failures that leave no window to report in, such as no usable GPU
// (§15.12). It returns [ErrNoDialog] when it cannot show one; callers
// should also print the message.
func ShowError(title, text string) error {
	argv := dialogArgv(runtime.GOOS, exec.LookPath, os.Getenv, title, text)
	if argv == nil {
		return ErrNoDialog
	}
	return exec.Command(argv[0], argv[1:]...).Run()
}
