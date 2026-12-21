//go:build trogon_rayquery && !rust && !(js && wasm)

package render

import (
	"os"
	"testing"
)

func TestNativeRayCoveragePixels(t *testing.T) {
	if os.Getenv("GOD3_GFX_BACKEND") != "vulkan" {
		t.Skip("set GOD3_GFX_BACKEND=vulkan for hardware ray queries")
	}
	s := newStage(t, 64, 64, Config{AntiAliasing: AAOff, HardwareRayQueries: true})
	requireRayDevice(t, s)
	rayCoveragePixels(t, s, true)
}

func TestNativeReflectedLightPixels(t *testing.T) {
	if os.Getenv("GOD3_GFX_BACKEND") != "vulkan" {
		t.Skip("set GOD3_GFX_BACKEND=vulkan for hardware ray queries")
	}
	s := newStage(t, 96, 96, Config{AntiAliasing: AAOff, HardwareRayQueries: true})
	requireRayDevice(t, s)
	reflectedLightPixels(t, s, true)
}

func TestNativeHybridReflectionPixels(t *testing.T) {
	if os.Getenv("GOD3_GFX_BACKEND") != "vulkan" {
		t.Skip("requires Vulkan ray queries")
	}
	s := newStage(t, 128, 128, Config{AntiAliasing: AATemporal, HardwareRayQueries: true})
	requireRayDevice(t, s)
	hybridReflectionPixels(t, s, true)
}
