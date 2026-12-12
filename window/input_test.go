package window

import (
	"strings"
	"testing"

	"github.com/gogpu/gpucontext"

	"github.com/trogonengine/core/contracts/platform"
)

// TestHIDKeys checks the mapping from gogpu's keys to HID usage IDs: known
// positions land on their HID codes, every key gogpu names outside the
// media, volume, browser and launch groups is mapped, and no two keys
// share a code.
func TestHIDKeys(t *testing.T) {
	spot := map[gpucontext.Key]platform.Key{
		gpucontext.KeyA: 0x04, gpucontext.KeyZ: 0x1D, gpucontext.Key1: 0x1E, gpucontext.Key0: 0x27,
		gpucontext.KeyEnter: 0x28, gpucontext.KeySpace: 0x2C, gpucontext.KeyF1: 0x3A, gpucontext.KeyF12: 0x45,
		gpucontext.KeyF13: 0x68, gpucontext.KeyF24: 0x73, gpucontext.KeyNumpad1: 0x59, gpucontext.KeyNumpad9: 0x61,
		gpucontext.KeyNumpad0: 0x62, gpucontext.KeyRightSuper: 0xE7, gpucontext.KeyUp: 0x52,
	}
	for k, want := range spot {
		if got, ok := hidKey(k); !ok || got != want {
			t.Errorf("hidKey(%v) = %#x, %v; want %#x", k, got, ok, want)
		}
	}
	seen := map[platform.Key]gpucontext.Key{}
	for k := gpucontext.Key(1); k < 512; k++ {
		name := k.String()
		if name == "Unknown" || strings.HasPrefix(name, "Key(") {
			continue // not a key gogpu names
		}
		code, ok := hidKey(k)
		if !ok {
			if k >= gpucontext.KeyMediaPlayPause && k != gpucontext.KeyContextMenu {
				continue // media, volume, browser and launch keys have no HID keyboard-page code
			}
			t.Errorf("gogpu key %v (%d) has no HID code", k, k)
			continue
		}
		if code == 0 || code >= 256 {
			t.Errorf("gogpu key %v maps to %#x, outside the snapshot's codes", k, code)
		}
		if prev, dup := seen[code]; dup {
			t.Errorf("gogpu keys %v and %v both map to %#x", prev, k, code)
		}
		seen[code] = k
	}
	if _, ok := hidKey(gpucontext.KeyUnknown); ok {
		t.Error("KeyUnknown has a HID code")
	}
}
