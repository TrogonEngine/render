package wgpu

import (
	"errors"
	"testing"

	"github.com/gogpu/gputypes"

	"github.com/trogonengine/core/contracts/gfx"
	"github.com/trogonengine/core/contracts/texcodec"
)

// Every engine format has a library format with the same block shape and
// colour space, and back; the compression features map both ways.
func TestTextureFormatPairs(t *testing.T) {
	for f := gfx.FormatRGBA8Unorm; f < gfx.NumTextureFormats; f++ {
		w, err := textureFormat(f)
		if err != nil {
			t.Errorf("%s: %v", f, err)
			continue
		}
		if back, err := fromTextureFormat(w); err != nil || back != f {
			t.Errorf("%s -> %v -> %s (%v)", f, w, back, err)
		}
		if f.IsCompressed() {
			bw, bh := w.BlockDimensions()
			if bw != f.BlockSize() || bh != f.BlockSize() || w.IsSrgb() != f.IsSRGB() {
				t.Errorf("%s maps to %v: %dx%d blocks, sRGB %v", f, w, bw, bh, w.IsSrgb())
			}
		}
	}
	for _, c := range []struct {
		lib gputypes.Feature
		gfx gfx.Features
	}{
		{gputypes.FeatureTextureCompressionBC, gfx.FeatureTextureCompressionBC},
		{gputypes.FeatureTextureCompressionETC2, gfx.FeatureTextureCompressionETC2},
		{gputypes.FeatureTextureCompressionASTC, gfx.FeatureTextureCompressionASTC},
	} {
		if got := fromFeatures(gputypes.Features(c.lib)); got != c.gfx {
			t.Errorf("%v maps to %#x, want %#x", c.lib, got, c.gfx)
		}
	}
}

// On the test device a compressed texture is created only with its
// feature; ETC2 data then uploads in place.
func TestCompressedTextureNeedsFeature(t *testing.T) {
	d := openTest(t)
	defer d.Close()
	for _, f := range []gfx.TextureFormat{gfx.FormatETC2RGBA8UnormSRGB, gfx.FormatEACRG11Unorm, gfx.FormatASTC4x4Unorm, gfx.FormatASTC8x8UnormSRGB} {
		id, err := d.CreateTexture(&gfx.TextureDesc{Label: f.String(), Width: 16, Height: 16, Format: f, Usage: gfx.TextureSampled | gfx.TextureCopyDst})
		if !d.Caps().Features.Samples(f) {
			if !errors.Is(err, gfx.ErrUnsupported) {
				t.Errorf("%s without %#x: %v", f, f.Feature(), err)
			}
			continue
		}
		if err != nil {
			t.Fatalf("%s: %v", f, err)
		}
		pix := make([]byte, 16*16*4)
		for i := range pix {
			pix[i] = byte(i * 7)
		}
		data, err := texcodec.Encode(f, pix, 16, 16)
		if err != nil {
			t.Fatal(err)
		}
		if err := d.WriteTexture(id, 0, 0, data); err != nil {
			t.Errorf("%s: %v", f, err)
		}
		if err := d.Release(id.Resource()); err != nil {
			t.Fatal(err)
		}
	}
}
