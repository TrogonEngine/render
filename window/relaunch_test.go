package window

import (
	"os"
	"slices"
	"strconv"
	"testing"
)

// relaunchChildEnv marks the test binary started by TestRelaunch.
const relaunchChildEnv = "GOD3_RELAUNCH_TEST_CHILD"

// TestRelaunchChild is the process TestRelaunch starts: it exits with 40
// plus the relaunch count it sees, so the parent can check both the exit
// status and the count.
func TestRelaunchChild(t *testing.T) {
	if os.Getenv(relaunchChildEnv) == "" {
		t.Skip("child of TestRelaunch")
	}
	os.Exit(40 + Relaunches())
}

func TestRelaunch(t *testing.T) {
	if testing.Short() {
		t.Skip("starts a subprocess")
	}
	t.Setenv(relaunchChildEnv, "1")
	args := os.Args
	t.Cleanup(func() { os.Args = args })
	os.Args = []string{args[0], "-test.run=^TestRelaunchChild$", "-test.count=1"}

	for n := range MaxRelaunches {
		t.Setenv(RelaunchEnv, strconv.Itoa(n))
		if !CanRelaunch() {
			t.Fatalf("CanRelaunch false after %d relaunches", n)
		}
		code, err := Relaunch()
		if err != nil {
			t.Fatal(err)
		}
		if want := 40 + n + 1; code != want {
			t.Errorf("after %d relaunches: the new process exited %d, want %d (count %d)", n, code, want, n+1)
		}
	}

	// The last relaunch may not relaunch again: a device that keeps being
	// lost ends in an error, not a loop.
	t.Setenv(RelaunchEnv, strconv.Itoa(MaxRelaunches))
	if CanRelaunch() {
		t.Error("CanRelaunch true at the limit")
	}
	if _, err := Relaunch(); err == nil {
		t.Error("Relaunch at the limit: no error")
	}
}

func TestRelaunches(t *testing.T) {
	for _, tc := range []struct {
		env  string
		want int
	}{{"", 0}, {"1", 1}, {"2", 2}, {"x", 0}, {"-3", 0}} {
		t.Setenv(RelaunchEnv, tc.env)
		if got := Relaunches(); got != tc.want {
			t.Errorf("%s=%q: Relaunches %d, want %d", RelaunchEnv, tc.env, got, tc.want)
		}
	}
	env := relaunchEnv([]string{"A=1", RelaunchEnv + "=1", "B=2"}, 2)
	if !slices.Equal(env, []string{"A=1", "B=2", RelaunchEnv + "=2"}) {
		t.Errorf("relaunchEnv = %q", env)
	}
}
