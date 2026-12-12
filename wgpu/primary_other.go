//go:build !linux && !windows && !darwin

package wgpu

import "github.com/trogonengine/core/contracts/gfx"

// On other platforms (js/wasm included) the software backend is the only
// one known to work headless.
const primaryBackend = gfx.BackendSoftware
