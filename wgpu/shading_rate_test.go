package wgpu

import (
	"errors"
	"testing"

	"github.com/trogonengine/core/contracts/gfx"
)

// A device without shading rates refuses all of it, and one with them knows
// its tiles and refuses rates that do not exist.
func TestShadingRateLimits(t *testing.T) {
	d := openTest(t)
	defer d.Close()
	target, err := d.CreateTexture(&gfx.TextureDesc{Label: "target", Width: 64, Height: 64, Format: gfx.FormatRGBA8Unorm, Usage: gfx.TextureRenderTarget})
	if err != nil {
		t.Fatal(err)
	}
	draw := func(rate gfx.ShadingRate) error {
		var l gfx.CommandList
		l.BeginPass(gfx.RenderPassDesc{Color: gfx.ColorAttachment{Target: target}})
		l.SetShadingRate(rate)
		l.EndPass()
		_, err := d.Submit(&l)
		return err
	}
	if err := draw(gfx.ShadingRate1x1); err != nil {
		t.Error("the full rate:", err)
	}
	if err := draw(3); !errors.Is(err, gfx.ErrUnsupported) {
		t.Error("a rate that does not exist:", err)
	}
	desc := gfx.TextureDesc{Label: "rates", Width: 4, Height: 4, Format: gfx.FormatR8Uint, Usage: gfx.TextureRenderTarget | gfx.TextureShadingRate}
	_, err = d.CreateTexture(&desc)
	w, h := d.ShadingRateTile()
	if !d.Caps().Features.Has(gfx.FeatureVariableRateShading) {
		if !errors.Is(err, gfx.ErrUnsupported) || w != 0 || h != 0 || !errors.Is(draw(gfx.ShadingRate2x2), gfx.ErrUnsupported) {
			t.Error("without the feature:", err, w, h)
		}
		return
	}
	if err != nil || w == 0 || h == 0 || draw(gfx.ShadingRate2x2) != nil {
		t.Error("with the feature:", err, w, h)
	}
	desc.Format = gfx.FormatR8Unorm
	if _, err = d.CreateTexture(&desc); err == nil {
		t.Error("accepted rates in r8unorm")
	}
}
