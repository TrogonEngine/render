//go:build trogon_rayquery && !rust && !(js && wasm)

package render

import (
	"os"
	"testing"
)

func TestNativeCausticMirror(t *testing.T) {
	if os.Getenv("GOD3_GFX_BACKEND") != "vulkan" {
		t.Skip("requires Vulkan ray queries")
	}
	checkMirrorCaustic(t, Config{HardwareRayQueries: true})
}
