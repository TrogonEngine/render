package bc

import (
	"testing"

	"github.com/trogonengine/core/contracts/gfx"
)

func TestAlphaPlane(t *testing.T) {
	for _, f := range []gfx.TextureFormat{gfx.FormatBC1RGBAUnormSRGB, gfx.FormatBC3RGBAUnorm, gfx.FormatBC7RGBAUnormSRGB} {
		src := make([]byte, 7*5*4)
		for i := range 35 {
			src[4*i+3] = byte(i * 7)
		}
		blocks, err := Encode(f, 7, 5, src)
		if err != nil {
			t.Fatal(err)
		}
		rgba, err := Decode(f, 7, 5, blocks)
		if err != nil {
			t.Fatal(err)
		}
		plane, err := AlphaPlane(f, 7, 5, blocks)
		if err != nil {
			t.Fatal(err)
		}
		for i := range 35 {
			a := byte(255)
			if plane != nil {
				a = plane[i]
			}
			if a != rgba[i*4+3] {
				t.Fatalf("%v texel %d alpha %d, expected %d", f, i, a, rgba[i*4+3])
			}
		}
	}
}
