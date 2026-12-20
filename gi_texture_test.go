package render

import (
	"bytes"
	"errors"
	"math"
	"testing"

	"github.com/trogonengine/core/contracts/gfx"
	"github.com/trogonengine/render/bc"
)

func TestGITextureDataRaw(t *testing.T) {
	for _, f := range []gfx.TextureFormat{gfx.FormatRGBA8Unorm, gfx.FormatRGBA8UnormSRGB, gfx.FormatBGRA8Unorm, gfx.FormatBGRA8UnormSRGB} {
		src := &gfx.TextureData{
			Label: "cutout", OmittedMips: 1, Width: 2, Height: 1, Format: f,
			Mips: [][]byte{{0, 10, 20, 0, 80, 90, 100, 255}, {40, 50, 60, 128}},
		}
		got, err := GITextureData(src)
		if err != nil {
			t.Fatal(err)
		}
		if got == src || got.Label != src.Label || got.OmittedMips != 1 || got.Format != f ||
			got.Width != 2 || got.Height != 1 || len(got.Mips) != 1 || &got.Mips[0][0] != &src.Mips[0][0] {
			t.Fatalf("%s: incorrect retained level %+v", f, got)
		}
		got.Mips[0] = nil
		if len(src.Mips) != 2 || len(src.Mips[0]) != 8 {
			t.Fatalf("%s: shared mip list", f)
		}
	}
}

func TestGITextureDataCompressed(t *testing.T) {
	// A partial final block must be cropped to the supplied mip dimensions.
	rgba := bytes.Repeat([]byte{255, 0, 0, 128}, 6*2)
	for _, f := range []gfx.TextureFormat{
		gfx.FormatBC1RGBAUnorm, gfx.FormatBC1RGBAUnormSRGB,
		gfx.FormatBC3RGBAUnorm, gfx.FormatBC3RGBAUnormSRGB,
		gfx.FormatBC7RGBAUnorm, gfx.FormatBC7RGBAUnormSRGB,
	} {
		data, err := bc.Encode(f, 6, 2, rgba)
		if err != nil {
			t.Fatal(err)
		}
		src := &gfx.TextureData{Width: 6, Height: 2, Format: f, Mips: [][]byte{data}}
		got, err := GITextureData(src)
		if err != nil {
			t.Fatal(err)
		}
		if got.Width != 6 || got.Height != 2 || got.Format != bc.DecodedFormat(f) || len(got.Mips) != 1 ||
			len(got.Mips[0]) != len(rgba) || src.Format != f {
			t.Fatalf("%s: incorrect decoded level %+v", f, got)
		}
		clear(data)
		alpha := byte(128)
		if f == gfx.FormatBC1RGBAUnorm || f == gfx.FormatBC1RGBAUnormSRGB {
			alpha = 255
		}
		pixel := got.Mips[0][len(rgba)-4:]
		if pixel[0] < 250 || pixel[1] > 5 || pixel[2] > 5 || math.Abs(float64(pixel[3])-float64(alpha)) > 1 {
			t.Fatalf("%s: decoded red texel with alpha %d as %v", f, alpha, pixel)
		}
	}
}

func TestGITextureDataRejectsMalformed(t *testing.T) {
	for _, src := range []*gfx.TextureData{
		nil,
		{Width: 1, Height: 1, Format: gfx.FormatRGBA8Unorm},
		{Width: 1, Format: gfx.FormatRGBA8Unorm, Mips: [][]byte{{}}},
		{Width: 1, Height: 1, Format: gfx.FormatR8Unorm, Mips: [][]byte{{0}}},
		{Width: 1, Height: 1, Format: gfx.FormatRGBA8Unorm, Mips: [][]byte{{0, 1, 2}}},
		{Width: 4, Height: 4, Format: gfx.FormatBC3RGBAUnorm, Mips: [][]byte{make([]byte, 8)}},
		{Width: ^uint32(0), Height: 4, Format: gfx.FormatBC1RGBAUnorm, Mips: [][]byte{{}}},
	} {
		if got, err := GITextureData(src); err == nil || got != nil {
			t.Fatalf("accepted malformed input %+v", src)
		}
	}
	src := &gfx.TextureData{Width: 4, Height: 4, Format: gfx.FormatBC7RGBAUnorm, Mips: [][]byte{make([]byte, 16)}}
	if _, err := GITextureData(src); !errors.Is(err, bc.ErrUnsupportedMode) {
		t.Fatalf("lost BC7 decoder error: %v", err)
	}
}
