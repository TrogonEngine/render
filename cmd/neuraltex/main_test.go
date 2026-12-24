package main

import (
	"bytes"
	"errors"
	"image"
	"image/color"
	"image/jpeg"
	"image/png"
	"os"
	"path/filepath"
	"testing"

	"github.com/trogonengine/render/neuraltexture"
)

func TestMipChain(t *testing.T) {
	// Use an odd width and a nonzero origin. Only the last column is white.
	im := image.NewNRGBA(image.Rect(1, 2, 4, 4))
	for y := 2; y < 4; y++ {
		im.SetNRGBA(3, y, color.NRGBA{255, 255, 255, 255})
	}
	for _, linear := range []bool{true, false} {
		chain := mipChain(im, linear)
		want := byte(156)
		if linear {
			want = 85
		}
		if chain.Format.IsSRGB() == linear || len(chain.Mips) != 2 || !bytes.Equal(chain.Mips[1], []byte{want, want, want, 85}) {
			t.Fatal("invalid 1x1 level", linear, chain)
		}
	}
}

func TestConvert(t *testing.T) {
	dir := t.TempDir()
	tex := filepath.Join(dir, "texture.TNTC")
	preview := filepath.Join(dir, "mip.png")
	for _, ext := range []string{".jpg", ".png"} {
		path := filepath.Join(dir, "source"+ext)
		im := image.NewNRGBA(image.Rect(0, 0, 65, 31))
		for y := range 31 {
			for x := range 65 {
				im.SetNRGBA(x, y, color.NRGBA{byte(x * 3), byte(7 * y), 97, 255})
			}
		}
		f, err := os.Create(path)
		if err != nil {
			t.Fatal(err)
		}
		linear := ext == ".png"
		if linear {
			err = png.Encode(f, im)
		} else {
			err = jpeg.Encode(f, im, nil)
		}
		if err = errors.Join(err, f.Close()); err != nil {
			t.Fatal(err)
		}
		if err = convert(path, tex, linear, 0); err != nil {
			t.Fatal(err)
		}
		data, err := os.ReadFile(tex)
		if err != nil {
			t.Fatal(err)
		}
		d, err := neuraltexture.Open(data)
		if err != nil || d.Levels() != 7 || d.Format().IsSRGB() == linear {
			t.Fatal(err)
		}
		for _, mip := range []int{0, 3, 6} {
			if err := convert(tex, preview, false, mip); err != nil {
				t.Fatal(err)
			}
			raw, err := os.ReadFile(preview)
			if err != nil {
				t.Fatal(err)
			}
			img, err := png.Decode(bytes.NewReader(raw))
			if err != nil {
				t.Fatal(err)
			}
			b := img.Bounds()
			if b.Dx() != max(1, 65>>mip) || b.Dy() != max(1, 31>>mip) {
				t.Fatal(mip, b)
			}
			want, err := d.DecodeLevel(mip)
			if err != nil {
				t.Fatal(err)
			}
			for y := range b.Dy() {
				for x := range b.Dx() {
					c := color.NRGBAModel.Convert(img.At(x, y)).(color.NRGBA)
					i := (y*b.Dx() + x) * 4
					if !bytes.Equal([]byte{c.R, c.G, c.B, c.A}, want[i:i+4]) {
						t.Fatal("preview", x, y, mip)
					}
				}
			}
		}
		if convert(tex, preview, false, 7) == nil || convert(path, tex, false, 2) == nil || convert(tex, tex, false, 0) == nil || convert(path, preview, false, 0) == nil {
			t.Fatal("invalid conversion accepted")
		}
	}
}
