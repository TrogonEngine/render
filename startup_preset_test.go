package render

import (
	"testing"

	"github.com/trogonengine/render/null"
)

func TestStartupPresetAndPlayerOverride(t *testing.T) {
	r, dev := newRenderer(t, null.Config{}, Config{Preset: "Default", HardwareRayQueries: true})
	defer closeAll(t, r, dev)
	if r.Preset() != "Default" || !r.presetRays() {
		t.Fatal("hardware preference did not enable tracing")
	}
	if err := r.SetPreset("Low"); err != nil {
		t.Fatal(err)
	}
	if err := r.SetGraphicsFeatures(true, true, true); err != nil {
		t.Fatal(err)
	}
	if r.Preset() != "Low" || r.presetRays() {
		t.Fatal("startup preset replaced the player's selection")
	}
}
