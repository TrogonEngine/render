//go:build trogon_rayquery && !rust && !(js && wasm)

package render

import (
	"os"
	"testing"
)

func TestNativePixelGIReference(t *testing.T) {
	if os.Getenv("GOD3_GFX_BACKEND") != "vulkan" {
		t.Skip("requires Vulkan ray queries")
	}
	s := newStage(t, 120, 90, Config{NoBackgroundPrewarm: true, AntiAliasing: AAOff, HardwareRayQueries: true})
	requireRayDevice(t, s)
	pixelGIReference(t, s, true)
}
