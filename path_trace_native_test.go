//go:build trogon_rayquery && !rust && !(js && wasm)

package render

import (
	"os"
	"testing"
)

func nativePathStage(t *testing.T, w, h int, cfg Config) *stage {
	t.Helper()
	if os.Getenv("GOD3_GFX_BACKEND") != "vulkan" {
		t.Skip("requires Vulkan ray queries")
	}
	cfg.NoBackgroundPrewarm, cfg.HardwareRayQueries = true, true
	s := newStage(t, w, h, cfg)
	requireRayDevice(t, s)
	return s
}

func TestNativePathReference(t *testing.T) {
	s := nativePathStage(t, 120, 90, Config{AntiAliasing: AAOff})
	pathRoom(s)
	checkPathReference(t, s, true)
}

func TestNativeReservoirMean(t *testing.T) {
	checkReservoirs(t, nativePathStage(t, 120, 90, Config{AntiAliasing: AAOff}))
}

func TestNativePathGlass(t *testing.T) {
	checkPathGlass(t, nativePathStage(t, 120, 90, Config{AntiAliasing: AAOff}))
}

func TestNativePathDispersion(t *testing.T) {
	checkPathDispersion(t, nativePathStage(t, 120, 90, Config{AntiAliasing: AAOff}))
}
