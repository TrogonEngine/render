package render

import (
	"errors"
	"fmt"
	"testing"

	"github.com/trogonengine/core/contracts/gfx"
	"github.com/trogonengine/render/null"
	"github.com/trogonengine/render/wgpu"
)

// TestPrewarmCoversAllSettings changes every Video setting to every value
// after a load: no change may ask for a pipeline the load did not build.
func TestPrewarmCoversAllSettings(t *testing.T) {
	const window = gfx.FormatBGRA8Unorm
	r, dev := newRenderer(t, null.Config{Lag: 2}, Config{})
	defer closeAll(t, r, dev)
	m, err := r.CreateMesh(cube())
	if err != nil {
		t.Fatal(err)
	}
	// One material from before the call and one from after it.
	materials := make([]gfx.MaterialID, 2)
	if materials[0], err = r.CreateMaterial(&gfx.MaterialDesc{}); err != nil {
		t.Fatal(err)
	}
	r.PrewarmSettings(window)
	if materials[1], err = r.CreateMaterial(&gfx.MaterialDesc{Alpha: gfx.AlphaMask}); err != nil {
		t.Fatal(err)
	}
	p := litPacket(m)
	for i := range materials {
		p.Instances = append(p.Instances, p.Instances[0])
		p.Instances[len(p.Instances)-1].Material = materials[i]
	}
	waitPipelines(t, r)
	loaded := r.Stats().Pipelines

	combinations := 0
	for _, preset := range []string{"Low", "Default", "High"} {
		for _, aa := range []AntiAliasing{AAAuto, AAOff, AAFXAA, AAMSAA4x} {
			for _, scale := range []float32{0, .5, .75, 1} {
				for effects := range 8 {
					if err := r.SetPreset(preset); err != nil {
						t.Fatal(err)
					}
					if err := r.SetAntiAliasing(aa); err != nil {
						t.Fatal(err)
					}
					if err := r.SetResolutionScale(scale); err != nil {
						t.Fatal(err)
					}
					if err := r.SetEffects(effects&1 != 0, effects&2 != 0, effects&4 != 0); err != nil {
						t.Fatal(err)
					}
					if err := r.SetExposure(float32(effects%3) - 1); err != nil {
						t.Fatal(err)
					}
					if err := r.Render(p); err != nil {
						t.Fatal(err)
					}
					combinations++
					if s := r.Stats().Pipelines; s.Pipelines != loaded.Pipelines || s.Misses != loaded.Misses || s.InFrame != 0 || s.Pending != 0 {
						t.Fatal(fmt.Sprintf("%s, %s, scale %g, effects %03b:", preset, aa, scale, effects), fmt.Sprintf("pipelines %+v, after the load %+v", s, loaded))
					}
				}
			}
		}
	}
	// The window's own output is built too, in both forms.
	for _, fxaa := range []bool{false, true} {
		if _, ok := r.cache.peek(tonemapKey(window, fxaa)); !ok {
			t.Errorf("the window's tone mapper is missing with FXAA %v", fxaa)
		}
	}
	t.Logf("%d combinations with %d pipelines", combinations, loaded.Pipelines)
}

func TestPrewarmSettingsOnSoftware(t *testing.T) {
	dev, err := wgpu.Open(wgpu.Config{Backend: gfx.BackendSoftware})
	if err != nil {
		t.Fatal(err)
	}
	r, err := New(dev, Config{Logger: quietLogger()})
	if err != nil {
		t.Fatal(err)
	}
	defer func() {
		if err := errors.Join(r.Close(), dev.Close()); err != nil {
			t.Error(err)
		}
	}()
	r.PrewarmSettings()
	for _, k := range r.BuiltinKeys() {
		if k.SampleCount > 1 {
			t.Fatal("multisampled pipelines asked of the software driver")
		}
	}
}
