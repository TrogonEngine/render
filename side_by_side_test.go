package render

import (
	"os"
	"testing"

	"github.com/trogonengine/core/contracts/gfx"
)

// sideBySide lets a slow test run along with others when it draws in software,
// which takes one processor per test. Tests on a graphics card stay one at a
// time, because they would share its memory. The test needs a device of its own
// and must not measure time or allocations.
func sideBySide(t *testing.T) {
	t.Helper()
	switch gfx.Backend(os.Getenv("GOD3_GFX_BACKEND")) {
	case "", gfx.BackendSoftware:
		t.Parallel()
	}
}

// SideBySide is for the tests outside the package.
var SideBySide = sideBySide
