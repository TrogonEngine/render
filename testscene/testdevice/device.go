// Package testdevice selects the graphics device for integration tests.
// A requested backend must be available so the test exercises that backend.
package testdevice

import (
	"os"

	"github.com/trogonengine/core/contracts/gfx"
	"github.com/trogonengine/render/wgpu"
)

// Open reads the test backend from the environment. Tests without an
// explicit selection use the software device. The caller owns the device.
func Open() (gfx.Device, error) {
	backend := gfx.Backend(os.Getenv("GOD3_GFX_BACKEND"))
	if backend == "" {
		backend = gfx.BackendSoftware
	}
	return wgpu.Open(wgpu.Config{Backend: backend, NoFallback: true})
}
