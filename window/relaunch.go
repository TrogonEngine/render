package window

import (
	"errors"
	"fmt"
	"os"
	"os/exec"
	"strconv"
	"strings"
)

// Relaunching after a lost GPU device (decision 0020, option B): gogpu ends
// its run when the window's device is lost and cannot run again in the same
// process, so the game writes a crash report and starts itself again.

// MaxRelaunches is how many times in a row a process tree relaunches
// itself. A device lost again in the last relaunch is shown as an error
// instead, so a driver that keeps failing does not loop.
const MaxRelaunches = 2

// RelaunchEnv is the environment variable that carries the relaunch count
// to the new process.
const RelaunchEnv = "GOD3_RELAUNCHES"

// Relaunches returns how many relaunches led to this process: 0 for one
// the user started.
func Relaunches() int {
	n, err := strconv.Atoi(os.Getenv(RelaunchEnv))
	if err != nil || n < 0 {
		return 0
	}
	return n
}

// CanRelaunch reports whether this process may relaunch itself once more.
func CanRelaunch() bool { return Relaunches() < MaxRelaunches }

// Relaunch starts this executable again with the same arguments and
// environment, plus [RelaunchEnv] one higher, on the same standard input,
// output and error, and waits for it. It returns the new process's exit
// status, for this process to exit with, so whoever started the game (a
// launcher, a terminal, a test) sees one run that ends when the game does.
//
// The new process starts the session from its command line; restoring the
// session itself (scenes, camera, unsaved edits) arrives with saves and the
// editor's journal.
func Relaunch() (int, error) {
	if !CanRelaunch() {
		return 0, fmt.Errorf("window: relaunched %d times already", Relaunches())
	}
	exe, err := os.Executable()
	if err != nil {
		return 0, fmt.Errorf("window: relaunch: %w", err)
	}
	cmd := exec.Command(exe, os.Args[1:]...)
	cmd.Env = relaunchEnv(os.Environ(), Relaunches()+1)
	cmd.Stdin, cmd.Stdout, cmd.Stderr = os.Stdin, os.Stdout, os.Stderr
	err = cmd.Run()
	var exit *exec.ExitError
	if errors.As(err, &exit) {
		return exit.ExitCode(), nil
	}
	if err != nil {
		return 0, fmt.Errorf("window: relaunch: %w", err)
	}
	return 0, nil
}

// relaunchEnv returns env with RelaunchEnv set to n.
func relaunchEnv(env []string, n int) []string {
	out := make([]string, 0, len(env)+1)
	for _, kv := range env {
		if !strings.HasPrefix(kv, RelaunchEnv+"=") {
			out = append(out, kv)
		}
	}
	return append(out, RelaunchEnv+"="+strconv.Itoa(n))
}
